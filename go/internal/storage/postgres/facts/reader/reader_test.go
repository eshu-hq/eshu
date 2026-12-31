// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

var epoch = time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

func row(factID, scopeID, generationID, kind string, observed time.Time) []any {
	return []any{
		factID, scopeID, generationID, kind, "key-" + factID,
		"1.0.0", "git", int64(1), "high", "git",
		"src-" + factID, "file:///x/" + factID, "rec-" + factID,
		observed, false, []byte(`{}`),
	}
}

func isTargetsQuery(query string) bool { return strings.Contains(query, "jsonb_agg") }

// router answers the delta-target lookup with no delta scopes and every fact
// page from pages, keyed by the fact_kind argument (args[1], after the
// leading QueryExecMode).
func router(pages map[string][]fake.Rows, calls map[string]int) fake.Route {
	return func(query string, args []any) (*fake.Rows, bool) {
		if isTargetsQuery(query) {
			return &fake.Rows{}, true
		}
		kind, _ := args[1].(string)
		idx := calls[kind]
		calls[kind]++
		if idx >= len(pages[kind]) {
			return &fake.Rows{}, true
		}
		page := pages[kind][idx]
		return &page, true
	}
}

func TestStatementsAreIndexEligibleAndPrunePartitions(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"active": activeQuery("file"),
		"base":   baseQuery("file"),
		"scope":  scopeQuery("file"),
	} {
		if !strings.Contains(query, "fact.is_tombstone = FALSE") {
			t.Errorf("%s statement must filter tombstones with the literal the partial index requires", name)
		}
		if !strings.Contains(query, "fact.domain_family IN ('code')") {
			t.Errorf("%s statement must bake the single-family literal so the planner prunes at plan time:\n%s", name, query)
		}
		if strings.Contains(query, "domain_family = ANY") {
			t.Errorf("%s statement must not bind domain_family as a parameter: it does not prune on generic plans", name)
		}
	}
}

func TestStatementsFailClosedToAllFamiliesForUnknownKind(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"active": activeQuery("no.such.kind"),
		"base":   baseQuery("no.such.kind"),
		"scope":  scopeQuery("no.such.kind"),
	} {
		if !strings.Contains(query, pgshared.AllDomainFamiliesPredicateLiteral) {
			t.Errorf("%s statement: an unmapped kind must bind every family, never drop rows:\n%s", name, query)
		}
	}
}

func TestBasePairsFollowOverlayBaseGenerationSelection(t *testing.T) {
	t.Parallel()

	targets := []overlay.Target{
		{ScopeID: "legacy", GenerationID: "d1", Commits: deltachain.CommitsFor("c1", ""), BaseCandidates: []string{"b1", "b2"}},
		{ScopeID: "incremental", GenerationID: "d2", DeltaIncremental: true, BaseCandidates: []string{"b3"}},
		{ScopeID: "no-baseline", GenerationID: "d3", BaseCandidates: []string{"b4"}},
	}
	pairs := basePairs(targets)
	if got := strings.Join(pairs.scopes, ","); got != "legacy,legacy,incremental" {
		t.Fatalf("pair scopes = %s, want legacy,legacy,incremental: a delta with neither baseline nor incremental chain needs no base", got)
	}
	ids, scan := overlay.BaseGenerations(targets)
	if !scan || strings.Join(ids, ",") != strings.Join(slices.Sorted(slices.Values(pairs.generations)), ",") {
		t.Fatalf("pairs %v disagree with overlay.BaseGenerations %v", pairs.generations, ids)
	}
}

func TestListActiveFactsByKindsPagesWithKeysetAndStops(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	calls := map[string]int{}
	q.Routes = []fake.Route{router(map[string][]fake.Rows{
		"file": {
			{Data: [][]any{row("f1", "s1", "g1", "file", epoch), row("f2", "s1", "g1", "file", epoch.Add(time.Second))}},
			{Data: [][]any{row("f3", "s2", "g2", "file", epoch)}},
		},
	}, calls)}

	r := New(Env{DB: q, PageSize: 2})
	got, err := r.ListActiveFactsByKinds(context.Background(), []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	var ids []string
	for _, e := range got {
		ids = append(ids, e.FactID)
	}
	if want := "f1,f2,f3"; strings.Join(ids, ",") != want {
		t.Fatalf("fact ids = %v, want %s", ids, want)
	}

	var pageArgs [][]any
	for _, call := range q.Queries {
		if !isTargetsQuery(call.Query) {
			pageArgs = append(pageArgs, call.Args)
		}
	}
	if len(pageArgs) != 2 {
		t.Fatalf("page queries = %d, want 2 (full page then short page)", len(pageArgs))
	}
	// Second page resumes strictly after the last row of the first: args are
	// QueryExecMode, kind, scope_id, generation_id, observed_at, fact_id, limit.
	second := pageArgs[1]
	if second[2] != "s1" || second[3] != "g1" || second[5] != "f2" || second[6] != 2 {
		t.Fatalf("second page cursor args = %v, want scope s1 gen g1 fact f2 limit 2", second)
	}
	if first := pageArgs[0]; first[2] != "" || first[3] != "" || first[5] != "" {
		t.Fatalf("first page must start from the empty sentinel cursor, got %v", first)
	}
}

func TestListActiveFactsByKindsOrdersByKindThenKeyset(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	calls := map[string]int{}
	q.Routes = []fake.Route{router(map[string][]fake.Rows{
		"alpha": {{Data: [][]any{row("a1", "s9", "g9", "alpha", epoch)}}},
		"beta":  {{Data: [][]any{row("b1", "s1", "g1", "beta", epoch)}}},
	}, calls)}
	r := New(Env{DB: q, PageSize: 10})

	// Kinds arrive unsorted, duplicated and padded: the result is
	// deterministic regardless.
	got, err := r.ListActiveFactsByKinds(context.Background(), []string{" beta", "alpha", "beta", ""})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	if len(got) != 2 || got[0].FactID != "a1" || got[1].FactID != "b1" {
		t.Fatalf("rows = %+v, want a1 (alpha) then b1 (beta)", got)
	}
	if calls["beta"] != 1 || calls["alpha"] != 1 {
		t.Fatalf("each distinct kind must be read once, got %v", calls)
	}
}

func TestListActiveFactsByKindsOrdersDeltaMergedRowsByKindThenKeyset(t *testing.T) {
	t.Parallel()

	deltaRepo := row("repo-delta", "s1", "g1-d", "repository", epoch.Add(10*time.Second))
	deltaRepo[15] = []byte(`{"delta_generation":true}`)

	activeByKind := map[string][][]any{
		"alpha": {
			row("a-s1-delta", "s1", "g1-d", "alpha", epoch.Add(4*time.Second)),
			row("a-s2-active", "s2", "g2-a", "alpha", epoch.Add(1*time.Second)),
		},
		"beta": {
			row("b-s1-delta", "s1", "g1-d", "beta", epoch.Add(2*time.Second)),
		},
	}
	baseByKind := map[string][][]any{
		"alpha": {
			row("a-s1-base", "s1", "g1-b", "alpha", epoch.Add(3*time.Second)),
		},
		"beta": {
			row("b-s1-base", "s1", "g1-b", "beta", epoch),
		},
	}

	activeCalls := map[string]int{}
	baseCalls := map[string]int{}
	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		switch {
		case isTargetsQuery(query):
			return &fake.Rows{Data: [][]any{{"s1", "g1-d", "base-sha", "union-sha", `["g1-b"]`, false}}}, true
		case strings.Contains(query, "unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)"):
			return &fake.Rows{Data: [][]any{{"s1", "g1-b", "completed"}}}, true
		case query == overlay.InputsQuery:
			return &fake.Rows{Data: [][]any{deltaRepo}}, true
		case strings.Contains(query, "unnest($7"):
			kind, _ := args[1].(string)
			baseCalls[kind]++
			if baseCalls[kind] > 1 {
				return &fake.Rows{}, true
			}
			return &fake.Rows{Data: baseByKind[kind]}, true
		case strings.Contains(query, "FROM fact_records AS fact"):
			kind, _ := args[1].(string)
			activeCalls[kind]++
			if activeCalls[kind] > 1 {
				return &fake.Rows{}, true
			}
			return &fake.Rows{Data: activeByKind[kind]}, true
		}
		return &fake.Rows{}, true
	}}

	// overlay.BaseWithRefusals returns merged rows ordered by (observed_at,
	// fact_id) — b-s1-base, a-s2-active, b-s1-delta, a-s1-base, a-s1-delta —
	// so ListActiveFactsByKinds must re-establish (fact_kind, scope_id,
	// generation_id, observed_at, fact_id) order via sortByKeyset(merged).
	got, err := New(Env{DB: q, PageSize: 10}).ListActiveFactsByKinds(context.Background(), []string{"beta", "alpha"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	want := []string{"a-s1-base", "a-s1-delta", "a-s2-active", "b-s1-base", "b-s1-delta"}
	gotIDs := make([]string, len(got))
	for i, e := range got {
		gotIDs[i] = e.FactID
	}
	if !slices.Equal(gotIDs, want) {
		t.Fatalf("merged fact order = %v, want %v (fact_kind, scope_id, generation_id, observed_at, fact_id)", gotIDs, want)
	}
}

func TestSharedSnapshotReadsDeltaTargetsOnceAcrossInputs(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	calls := map[string]int{}
	q.Routes = []fake.Route{router(map[string][]fake.Rows{
		"file": {{Data: [][]any{row("f1", "s1", "g1", "file", epoch)}}},
		"repo": {{Data: [][]any{row("r1", "s1", "g1", "repo", epoch)}}},
	}, calls)}

	err := New(Env{DB: q, PageSize: 10}).WithSnapshot(context.Background(), func(fr FactReader) error {
		for _, kind := range []string{"file", "repo"} {
			if _, err := fr.ListActiveFactsByKinds(context.Background(), []string{kind}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithSnapshot() error = %v", err)
	}
	if q.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("repeatable-read transactions = %d, want exactly 1 shared across inputs", q.BeginReadOnlyRepeatableReadCalls)
	}
	targets := 0
	for _, call := range q.Queries {
		if isTargetsQuery(call.Query) {
			targets++
		}
	}
	if targets != 1 {
		t.Fatalf("delta target lookups = %d, want 1 per shared snapshot", targets)
	}
}

func TestStandaloneListActiveFactsByKindsOpensItsOwnSnapshot(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{router(nil, map[string]int{})}
	if _, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"}); err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	if q.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("standalone call must run in one repeatable-read snapshot, got %d", q.BeginReadOnlyRepeatableReadCalls)
	}
}

func TestListActiveFactsByKindsRefusesMissingDeltaBase(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		switch {
		case isTargetsQuery(query):
			// A delta-active scope with a baseline commit but no candidate base.
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `[]`, false}}}, true
		case strings.Contains(query, "unnest($7"):
			return &fake.Rows{}, true
		case strings.Contains(query, "FROM fact_records AS fact") || strings.Contains(query, "JOIN fact_records AS fact"):
			return &fake.Rows{Data: [][]any{row("f1", "s1", "gd", "file", epoch)}}, true
		}
		return &fake.Rows{}, true
	}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError so a rule pack never joins over delta-only rows", err)
	}
	if refused.ScopeID != "s1" || refused.Retryable() {
		t.Fatalf("refusal = %+v, want scope s1, not retryable", refused)
	}
}

func TestListActiveFactsByKindsRefusesMissingDeltaBaseWithNoLiveKindRows(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		switch {
		case isTargetsQuery(query):
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `[]`, false}}}, true
		case strings.Contains(query, "unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)"):
			return &fake.Rows{}, true
		}
		return &fake.Rows{}, true
	}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError when the delta has 0 live rows of the requested kind and the base is missing", err)
	}
	if refused.ScopeID != "s1" || refused.Retryable() {
		t.Fatalf("refusal = %+v, want scope s1, not retryable", refused)
	}
}

func TestListActiveFactsByKindsRefusesMissingIncrementalDeltaBaseWithNoLiveKindRows(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		if isTargetsQuery(query) {
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `[]`, true}}}, true
		}
		return &fake.Rows{}, true
	}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	var refused *DeltaBaseRefusedError
	if !errors.As(err, &refused) || refused.ScopeID != "s1" {
		t.Fatalf("error = %v, want *DeltaBaseRefusedError for unreached incremental scope s1", err)
	}
}

func TestListActiveFactsByKindsAllowsUnreachedIncrementalBaseWithNoLiveKindRows(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		if isTargetsQuery(query) {
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `["gb"]`, true}}}, true
		}
		if strings.Contains(query, "WITH RECURSIVE targets AS MATERIALIZED") {
			return &fake.Rows{Data: [][]any{
				{"s1", "gb", false, "completed", "union-sha"},
				{"s1", "gd", true, "active", "delta-sha"},
			}}, true
		}
		return &fake.Rows{}, true
	}}
	rows, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v, want success for a valid incremental base with 0 requested-kind rows", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}
}

func TestListActiveFactsByKindsIncrementalResolveErrorKeepsCause(t *testing.T) {
	t.Parallel()

	boom := errors.New("incremental resolve failed")
	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		if isTargetsQuery(query) {
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `[]`, true}}}, true
		}
		if strings.Contains(query, "WITH RECURSIVE targets AS MATERIALIZED") {
			return &fake.Rows{FailWith: boom}, true
		}
		return &fake.Rows{}, true
	}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want wrapped %v", err, boom)
	}
}

func TestListActiveFactsByKindsAllowsUnprunedBaseWithNoLiveKindRows(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		switch {
		case isTargetsQuery(query):
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `["gb"]`, false}}}, true
		case strings.Contains(query, "unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)"):
			return &fake.Rows{Data: [][]any{{"s1", "gb", "completed"}}}, true
		}
		return &fake.Rows{}, true
	}}
	rows, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v, want success when the unpruned base simply has 0 rows of the requested kind", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}
}

func TestListFactsByKindPagesPerKindWithoutTombstones(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		if !strings.Contains(query, "fact.scope_id = $2") {
			return nil, false
		}
		kind := args[1].(string)
		return &fake.Rows{Data: [][]any{row("x-"+kind, "s1", "g1", kind, epoch)}}, true
	}}
	got, err := New(Env{DB: q, PageSize: 10}).ListFactsByKind(context.Background(), "s1", "g1", []string{"b", "a"})
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v", err)
	}
	if len(got) != 2 || got[0].FactKind != "a" || got[1].FactKind != "b" {
		t.Fatalf("rows = %+v, want kind a then b", got)
	}
	if !strings.Contains(q.Queries[0].Query, "fact.is_tombstone = FALSE") {
		t.Fatal("same-scope read must exclude tombstones")
	}
}

func TestEmptyKindsReadNothingAndNilDatabaseIsAnError(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	r := New(Env{DB: q})
	if got, err := r.ListActiveFactsByKinds(context.Background(), []string{" ", ""}); err != nil || got != nil {
		t.Fatalf("blank kinds = %v, %v; want nil, nil", got, err)
	}
	if got, err := r.ListFactsByKind(context.Background(), "s", "g", nil); err != nil || got != nil {
		t.Fatalf("no kinds = %v, %v; want nil, nil", got, err)
	}
	if len(q.Queries) != 0 || q.BeginReadOnlyRepeatableReadCalls != 0 {
		t.Fatal("empty kind lists must not touch the database")
	}
	if _, err := New(Env{}).ListActiveFactsByKinds(context.Background(), []string{"file"}); err == nil {
		t.Fatal("nil database must be an error")
	}
	if _, err := New(Env{}).ListFactsByKind(context.Background(), "s", "g", []string{"file"}); err == nil {
		t.Fatal("nil database must be an error")
	}
}

func TestPageQueryErrorIsWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	q := &fake.ExecQueryer{Routes: []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		if isTargetsQuery(query) {
			return &fake.Rows{}, true
		}
		return &fake.Rows{FailWith: boom}, true
	}}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want wrapped %v", err, boom)
	}
}
