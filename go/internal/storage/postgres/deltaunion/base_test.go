// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

// deltaBaseTestRequests is four delta-active scopes, one per base shape: an
// active base, a superseded base retention pruned, a superseded base with no
// prune event, and no base at the union-base commit. Scope c is chained: its
// union-base commit differs from its fence commit.
func deltaBaseTestRequests() []factoverlay.LegacyBaseRequest {
	return []factoverlay.LegacyBaseRequest{
		{ScopeID: "scope-a", GenerationID: "delta-a", Commits: deltachain.CommitsFor("commit-a", "")},
		{ScopeID: "scope-b", GenerationID: "delta-b", Commits: deltachain.CommitsFor("commit-b", "")},
		{ScopeID: "scope-c", GenerationID: "delta-c", Commits: deltachain.CommitsFor("commit-c-active", "commit-c")},
		{ScopeID: "scope-d", GenerationID: "delta-d", Commits: deltachain.CommitsFor("commit-d", "")},
	}
}

// TestResolveDeltaBasesBatchesEveryScopeInTwoStatements pins the #10003
// round-trip contract: however many scopes a reader reached, base resolution
// sends one base lookup over every (scope, union-base commit) pair and one
// retention probe over the superseded bases only, and each scope keeps the
// outcome the per-scope rule gave it.
func TestResolveDeltaBasesBatchesEveryScopeInTwoStatements(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{
			{"scope-a", "base-a", "active"},
			{"scope-b", "base-b", "superseded"},
			{"scope-c", "base-c", "superseded"},
		}},
		{Data: [][]any{{generation.RetentionHashID("scope", "scope-b")}}},
	}}
	resolved, err := factoverlay.ResolveLegacyBases(context.Background(), factoverlay.Env{DB: database}, deltaBaseTestRequests())
	if err != nil {
		t.Fatalf("resolveDeltaBases() error = %v", err)
	}
	if got := len(database.Queries); got != 2 {
		t.Fatalf("statements = %d, want 2 (one base lookup, one probe)", got)
	}
	if database.Queries[0].Query != deltachain.BaseQuery || database.Queries[1].Query != deltachain.BasePrunedQuery {
		t.Fatalf("statements = [%q %q], want the base lookup then the probe", database.Queries[0].Query, database.Queries[1].Query)
	}
	wantLookup := []any{
		[]string{"scope-a", "scope-b", "scope-c", "scope-d"},
		[]string{"commit-a", "commit-b", "commit-c", "commit-d"},
	}
	if got := database.Queries[0].Args; !reflect.DeepEqual(got, wantLookup) {
		t.Fatalf("base lookup args = %#v, want %#v (union-base commits, in request order)", got, wantLookup)
	}
	wantProbe := []any{
		[]string{generation.RetentionHashID("scope", "scope-b"), generation.RetentionHashID("scope", "scope-c")},
		[]string{generation.RetentionHashID("generation", "base-b"), generation.RetentionHashID("generation", "base-c")},
	}
	if got := database.Queries[1].Args; !reflect.DeepEqual(got, wantProbe) {
		t.Fatalf("probe args = %#v, want only the superseded bases %#v", got, wantProbe)
	}
	if got := resolved["scope-a"]; got.BaseID != "base-a" || got.Refused != nil {
		t.Fatalf("scope-a = %+v, want the active base", got)
	}
	if got := resolved["scope-c"]; got.BaseID != "base-c" || got.Refused != nil {
		t.Fatalf("scope-c = %+v, want the intact superseded base", got)
	}
	for scopeID, commits := range map[string]deltachain.Commits{
		"scope-b": deltachain.CommitsFor("commit-b", ""),
		"scope-d": deltachain.CommitsFor("commit-d", ""),
	} {
		got := resolved[scopeID].Refused
		if got == nil || got.ScopeID != scopeID || got.BaselineCommitSHA != commits.Baseline || got.UnionBaseCommitSHA != commits.UnionBase {
			t.Fatalf("%s refusal = %+v, want a DeltaBaseMissingError naming the scope and both commits", scopeID, got)
		}
		if resolved[scopeID].BaseID != "" {
			t.Fatalf("%s base = %q, want none on refusal", scopeID, resolved[scopeID].BaseID)
		}
	}
}

// TestResolveDeltaBasesSkipsTheProbeWithoutASupersededBase keeps the
// common case at one statement: active and completed bases are never
// prune-eligible.
func TestResolveDeltaBasesSkipsTheProbeWithoutASupersededBase(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{"scope-a", "base-a", "active"}, {"scope-b", "base-b", "completed"}}},
	}}
	resolved, err := factoverlay.ResolveLegacyBases(context.Background(), factoverlay.Env{DB: database}, deltaBaseTestRequests()[:2])
	if err != nil {
		t.Fatalf("resolveDeltaBases() error = %v", err)
	}
	if got := len(database.Queries); got != 1 {
		t.Fatalf("statements = %d, want 1 (no probe without a superseded base)", got)
	}
	if resolved["scope-a"].BaseID != "base-a" || resolved["scope-b"].BaseID != "base-b" {
		t.Fatalf("resolved = %+v, want both bases", resolved)
	}
}

// TestResolveDeltaBasesProbeErrorRefusesOnlySupersededBases keeps #8181 in
// the batched form: a probe failure refuses every superseded base it
// covered, leaves an active base resolved, logs the cause per refused scope,
// and is not an error.
func TestResolveDeltaBasesProbeErrorRefusesOnlySupersededBases(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{"scope-a", "base-a", "active"}, {"scope-b", "base-b", "superseded"}, {"scope-c", "base-c", "superseded"}}},
		{FailWith: errors.New("retention probe outage")},
	}}
	var logs bytes.Buffer
	env := factoverlay.Env{
		DB:     database,
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	resolved, err := factoverlay.ResolveLegacyBases(context.Background(), env, deltaBaseTestRequests()[:3])
	if err != nil {
		t.Fatalf("resolveDeltaBases() error = %v, want nil (a probe outage is a refusal)", err)
	}
	if resolved["scope-a"].BaseID != "base-a" || resolved["scope-a"].Refused != nil {
		t.Fatalf("scope-a = %+v, want the active base kept", resolved["scope-a"])
	}
	for _, scopeID := range []string{"scope-b", "scope-c"} {
		if resolved[scopeID].Refused == nil {
			t.Fatalf("%s = %+v, want refused on a probe outage", scopeID, resolved[scopeID])
		}
	}
	if got := strings.Count(logs.String(), "delta union retention probe failed; refusing closed"); got != 2 {
		t.Fatalf("probe-failure debug lines = %d, want one per superseded scope:\n%s", got, logs.String())
	}
}

// TestResolveDeltaBasesFailsOnLookupErrorAndDuplicateScopes keeps a base
// lookup failure an error for the whole call (never a silent refusal), sends
// no statement for an empty request set, and refuses a duplicate scope
// before any statement.
func TestResolveDeltaBasesFailsOnLookupErrorAndDuplicateScopes(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: context.DeadlineExceeded}}}
	if _, err := factoverlay.ResolveLegacyBases(context.Background(), factoverlay.Env{DB: database}, deltaBaseTestRequests()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lookup failure error = %v, want the deadline error", err)
	}
	empty := &fake.ExecQueryer{}
	resolved, err := factoverlay.ResolveLegacyBases(context.Background(), factoverlay.Env{DB: empty}, nil)
	if err != nil || len(resolved) != 0 || len(empty.Queries) != 0 {
		t.Fatalf("empty requests = %v, %v, %d statements; want no result, no error, no statement", resolved, err, len(empty.Queries))
	}
	dup := &fake.ExecQueryer{}
	requests := append(deltaBaseTestRequests()[:1], deltaBaseTestRequests()[0])
	if _, err := factoverlay.ResolveLegacyBases(context.Background(), factoverlay.Env{DB: dup}, requests); err == nil || len(dup.Queries) != 0 {
		t.Fatalf("duplicate scope = %v with %d statements, want an error before any statement", err, len(dup.Queries))
	}
}

type deltaReadFakeQueryer struct {
	responses []deltaReadFakeRows
}

func (q *deltaReadFakeQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if len(q.responses) == 0 {
		return nil, errors.New("unexpected query")
	}
	resp := q.responses[0]
	q.responses = q.responses[1:]
	if resp.queryErr != nil {
		return nil, resp.queryErr
	}
	return &resp, nil
}

type deltaReadFakeRows struct {
	rows     [][]any
	queryErr error
	scanErr  error
	iterErr  error
	index    int
}

func (r *deltaReadFakeRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *deltaReadFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.index == 0 || r.index > len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index-1], len(dest))
	for i := range dest {
		switch dst := dest[i].(type) {
		case *bool:
			*dst = row[i].(bool)
		case *string:
			*dst = row[i].(string)
		case *[]byte:
			*dst = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported scan dest %T", dest[i])
		}
	}
	return nil
}

func (r *deltaReadFakeRows) Err() error   { return r.iterErr }
func (r *deltaReadFakeRows) Close() error { return nil }

func TestResolveDeltaBaseForReadErrorsAndNonDelta(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("target failure")
	if _, err := deltachain.ResolveForRead(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{queryErr: sentinel}},
	}, "s", "g", false); !errors.Is(err, sentinel) {
		t.Fatalf("query error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := deltachain.ResolveForRead(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{true, "b", ""}}, scanErr: sentinel}},
	}, "s", "g", false); !errors.Is(err, sentinel) {
		t.Fatalf("scan error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := deltachain.ResolveForRead(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{true, "b", ""}}, iterErr: sentinel}},
	}, "s", "g", false); !errors.Is(err, sentinel) {
		t.Fatalf("iter error = %v, want wrapped %v", err, sentinel)
	}
	res, err := deltachain.ResolveForRead(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{false, "", ""}}}},
	}, "s", "g", false)
	if err != nil || res.Resolved || res.Reason != "" {
		t.Fatalf("non-delta = (%+v, %v), want zero resolution and nil error", res, err)
	}
}

func TestResolveDeltaBaseFromCommitsBranches(t *testing.T) {
	t.Parallel()

	repoPayload := []byte(`{"delta_generation":true,"repo_path":"/repo","delta_relative_paths":["a.go"]}`)
	commits := deltachain.CommitsFor("commit-1", "")

	t.Run("superseded probe failure refuses closed", func(t *testing.T) {
		t.Parallel()

		q := &deltaReadFakeQueryer{responses: []deltaReadFakeRows{
			{rows: [][]any{{"scope-1", "base-1", "superseded"}}},
			{queryErr: errors.New("probe down")},
		}}
		res, err := deltachain.ResolveChainForRead(context.Background(), q, "scope-1", "delta-1", commits, false, false)
		if err != nil || res.Resolved || res.BaseGenerationID != "base-1" || res.BaseCommit != "commit-1" || res.Reason != deltachain.ReasonBaseProbeFailed {
			t.Fatalf("res=(%+v, %v), want base_probe_failed refusal", res, err)
		}
	})

	t.Run("non-empty base check propagates query error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("has-facts failure")
		q := &deltaReadFakeQueryer{responses: []deltaReadFakeRows{
			{rows: [][]any{{"scope-1", "base-1", "active"}}},
			{rows: [][]any{{"repository", repoPayload}}},
			{queryErr: sentinel},
		}}
		if _, err := deltachain.ResolveChainForRead(context.Background(), q, "scope-1", "delta-1", commits, false, true); !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
	})
}

func TestReadDeltaRepositoryScopeForReadErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("repo fact failure")
	if _, err := deltachain.ReadRepositoryScope(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{queryErr: sentinel}},
	}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("query error = %v, want wrapped %v", err, sentinel)
	}
	if _, err := deltachain.ReadRepositoryScope(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"repository", []byte("{}")}}, scanErr: sentinel}},
	}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("scan error = %v, want wrapped %v", err, sentinel)
	}
	var syntaxErr *json.SyntaxError
	if _, err := deltachain.ReadRepositoryScope(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"repository", []byte("{bad")}}}},
	}, "s", "g"); !errors.As(err, &syntaxErr) {
		t.Fatalf("bad json error = %v, want wrapped *json.SyntaxError", err)
	}
	if _, err := deltachain.ReadRepositoryScope(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"repository", []byte(nil)}}, iterErr: sentinel}},
	}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("iter error = %v, want wrapped %v", err, sentinel)
	}
}

func TestDeltaBaseHasFactsForReadErrorsAndValues(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("base facts failure")
	if has, err := deltachain.BaseHasFacts(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{queryErr: sentinel}},
	}, "s", "b"); has || !errors.Is(err, sentinel) {
		t.Fatalf("query error = (%v, %v), want (false, wrapped %v)", has, err, sentinel)
	}
	if has, err := deltachain.BaseHasFacts(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{true}}, scanErr: sentinel}},
	}, "s", "b"); has || !errors.Is(err, sentinel) {
		t.Fatalf("scan error = (%v, %v), want (false, wrapped %v)", has, err, sentinel)
	}
	if has, err := deltachain.BaseHasFacts(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{true}}, iterErr: sentinel}},
	}, "s", "b"); has || !errors.Is(err, sentinel) {
		t.Fatalf("iter error = (%v, %v), want (false, wrapped %v)", has, err, sentinel)
	}
	if has, err := deltachain.BaseHasFacts(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{true}}}},
	}, "s", "b"); !has || err != nil {
		t.Fatalf("present row = (%v, %v), want (true, nil)", has, err)
	}
	if has, err := deltachain.BaseHasFacts(context.Background(), &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{false}}}},
	}, "s", "b"); has || err != nil {
		t.Fatalf("false row = (%v, %v), want (false, nil)", has, err)
	}
}

func TestDeltaScopeTouchedPathsEdgeCases(t *testing.T) {
	t.Parallel()

	if got := deltachain.ScopeTouchedPaths(facts.DeltaScope{Deleted: []string{"del.go"}}); !reflect.DeepEqual(got, []string{"del.go"}) {
		t.Fatalf("deleted-only = %#v, want [del.go]", got)
	}
	if got := deltachain.ScopeTouchedPaths(facts.DeltaScope{Changed: []string{"", "/abs.go"}}); !reflect.DeepEqual(got, []string{"/abs.go"}) {
		t.Fatalf("no-repo-path = %#v, want [/abs.go]", got)
	}
	got := deltachain.ScopeTouchedPaths(facts.DeltaScope{
		RepoPath: "/repo",
		Changed:  []string{"/repo/", "/repo/a.go", "other/b.go"},
		Deleted:  []string{"", "/repo/c.go"},
	})
	want := []string{"/repo/", "/repo/a.go", "/repo/c.go", "a.go", "c.go", "other/b.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("repo-qualified = %#v, want %#v", got, want)
	}
}

func TestVerifyPriorChainFactsPresentBoundariesAndErrorWrapping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{}, "scope-1", nil); !present || err != nil {
		t.Fatalf("empty priorIDs = (%v, %v), want (true, nil)", present, err)
	}

	queryErr := errors.New("prior query boom")
	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{queryErr: queryErr}},
	}, "scope-1", []string{"gen-base"}); present || !errors.Is(err, queryErr) {
		t.Fatalf("query error = (%v, %v), want (false, wrapped %v)", present, err, queryErr)
	}

	scanErr := errors.New("prior scan boom")
	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"gen-base"}}, scanErr: scanErr}},
	}, "scope-1", []string{"gen-base"}); present || !errors.Is(err, scanErr) {
		t.Fatalf("scan error = (%v, %v), want (false, wrapped %v)", present, err, scanErr)
	}

	iterErr := errors.New("prior iter boom")
	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"gen-base"}}, iterErr: iterErr}},
	}, "scope-1", []string{"gen-base"}); present || !errors.Is(err, iterErr) {
		t.Fatalf("iter error = (%v, %v), want (false, wrapped %v)", present, err, iterErr)
	}

	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"gen-base"}}}},
	}, "scope-1", []string{"gen-base", "gen-d1"}); present || err != nil {
		t.Fatalf("missing mid link = (%v, %v), want (false, nil)", present, err)
	}

	if present, err := VerifyPriorChainFactsPresent(ctx, &deltaReadFakeQueryer{
		responses: []deltaReadFakeRows{{rows: [][]any{{"gen-base"}, {"gen-d1"}}}},
	}, "scope-1", []string{"gen-base", "gen-d1"}); !present || err != nil {
		t.Fatalf("all prior links present = (%v, %v), want (true, nil)", present, err)
	}
}

// TestDeltaunionTestBinaryRegistersRelationshipDiscoverer guards against the
// extracted deltaunion test binary losing its blank import of internal/relationships,
// which IngestionStore.CommitScopeGeneration requires for repository facts.
func TestDeltaunionTestBinaryRegistersRelationshipDiscoverer(t *testing.T) {
	t.Parallel()

	if got := facts.MustRelationshipDiscoverer(); got == nil {
		t.Fatal("facts.MustRelationshipDiscoverer() = nil, want registered discoverer")
	}
}
