// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeQueryer struct {
	queries   []string
	args      [][]any
	responses []fakeRows
}

func (f *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	if len(f.responses) == 0 {
		return nil, errors.New("unexpected query: " + query)
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	if resp.err != nil {
		return nil, resp.err
	}
	return &resp, nil
}

type fakeRows struct {
	rows    [][]any
	err     error
	scanErr error
	rowsErr error
	idx     int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d, _ = row[i].(string)
		case *bool:
			*d, _ = row[i].(bool)
		case *[]byte:
			*d, _ = row[i].([]byte)
		default:
			return errors.New("unsupported scan dest")
		}
	}
	return nil
}

func (r *fakeRows) Err() error   { return r.rowsErr }
func (r *fakeRows) Close() error { return nil }

func TestChainQueriesSupportMixedFencedToUnfencedEdges(t *testing.T) {
	t.Parallel()

	const wantPredicate = "(cur.baseline_sha <> '' AND g.source_commit_sha = cur.baseline_sha)"
	const badPredicate = "(t.union_base_sha <> '' AND cur.baseline_sha <> '' AND g.source_commit_sha = cur.baseline_sha)"
	for name, sql := range map[string]string{
		"ChainQuery":      ChainQuery,
		"BatchChainQuery": BatchChainQuery,
	} {
		if !strings.Contains(sql, wantPredicate) {
			t.Fatalf("%s missing mixed fenced->unfenced predicate %q", name, wantPredicate)
		}
		if strings.Contains(sql, badPredicate) {
			t.Fatalf("%s still contains broken predicate %q", name, badPredicate)
		}
	}
}

func TestResolveBatchThreeScopesInAtMostTwoStatements(t *testing.T) {
	t.Parallel()

	q := &fakeQueryer{
		responses: []fakeRows{
			{rows: [][]any{
				{"s1", "f1", false, "superseded", "c1"},
				{"s1", "d1", true, "superseded", "c2"},
				{"s1", "d2", true, "active", "c3"},
				{"s2", "f2", false, "active", ""},
				{"s2", "d2-fs", true, "active", ""},
				{"s3", "f3", false, "superseded", "x1"},
				{"s3", "d3", true, "active", "x2"},
			}},
			{rows: [][]any{{RetentionHashID("scope", "s3")}}},
		},
	}
	reqs := []BatchRequest{
		{ScopeID: "s1", GenerationID: "d2", Commits: CommitsFor("c2", "c1")},
		{ScopeID: "s2", GenerationID: "d2-fs", Commits: Commits{}},
		{ScopeID: "s3", GenerationID: "d3", Commits: CommitsFor("x1", "x1")},
	}
	resolved, err := ResolveBatch(context.Background(), q, nil, reqs)
	if err != nil {
		t.Fatalf("ResolveBatch() error = %v", err)
	}
	if len(q.queries) != 2 {
		t.Fatalf("statement count = %d, want 2 (1 BatchChainQuery + 1 BasePrunedQuery)", len(q.queries))
	}
	if resolved["s1"].Refused != nil || len(resolved["s1"].Chain) != 3 {
		t.Fatalf("s1 = %+v, want 3-link chain", resolved["s1"])
	}
	if resolved["s2"].Refused != nil || len(resolved["s2"].Chain) != 2 {
		t.Fatalf("s2 = %+v, want 2-link unfenced chain", resolved["s2"])
	}
	if resolved["s3"].Refused == nil {
		t.Fatalf("s3 = %+v, want refused (pruned)", resolved["s3"])
	}
}

func TestFoldEffectiveLiveFilePathsAndTouchedIntersection(t *testing.T) {
	t.Parallel()

	// F: {f1, f2, f3}; D1: adds {d1_a, d1_b}, deletes {f3} -> effective = {f1, f2, d1_a, d1_b} (4 files).
	byGen := map[string][]facts.Envelope{
		"f": {
			{FactKind: "file", StableFactKey: "file:f1", Payload: map[string]any{"relative_path": "f1.go"}},
			{FactKind: "file", StableFactKey: "file:f2", Payload: map[string]any{"relative_path": "f2.go"}},
			{FactKind: "file", StableFactKey: "file:f3", Payload: map[string]any{"relative_path": "f3.go"}},
		},
		"d1": {
			{FactKind: "repository", Payload: map[string]any{
				"path": "/repo", "delta_generation": true, "delta_incremental": true,
				"delta_relative_paths": []any{"d1_a.go", "d1_b.go"}, "delta_deleted_relative_paths": []any{"f3.go"},
			}},
			{FactKind: "file", StableFactKey: "file:d1_a", Payload: map[string]any{"relative_path": "d1_a.go"}},
			{FactKind: "file", StableFactKey: "file:d1_b", Payload: map[string]any{"relative_path": "d1_b.go"}},
		},
	}
	effective := FoldEffectiveLiveFilePaths([]string{"f", "d1"}, byGen)
	want := []string{"d1_a.go", "d1_b.go", "f1.go", "f2.go"}
	if !reflect.DeepEqual(effective, want) {
		t.Fatalf("FoldEffectiveLiveFilePaths = %v, want %v", effective, want)
	}
	d2Scope := facts.DeltaScope{IsDelta: true, RepoPath: "/repo"}
	// D2 deletes f3.go (already deleted in D1!) and d1_a.go (added in D1): only 1 effective file touched.
	touched := CountEffectivePathsTouched(effective, d2Scope, map[string]struct{}{
		"/repo/f3.go":   {},
		"/repo/d1_a.go": {},
	})
	if touched != 1 {
		t.Fatalf("CountEffectivePathsTouched = %d, want 1 (f3.go already gone in D1)", touched)
	}
}

func TestResolveUnfencedAnchor(t *testing.T) {
	t.Parallel()

	t.Run("active full returns anchor in 1 query", func(t *testing.T) {
		t.Parallel()
		q := &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"gen-f", "active"}}}}}
		id, err := ResolveUnfencedAnchor(context.Background(), q, "s1", "gen-d1")
		if err != nil || id != "gen-f" || len(q.queries) != 1 {
			t.Fatalf("ResolveUnfencedAnchor = (%q, %v, queries=%d), want (gen-f, nil, 1)", id, err, len(q.queries))
		}
	})

	t.Run("pruned superseded full fails closed with DeltaBaseMissingError", func(t *testing.T) {
		t.Parallel()
		q := &fakeQueryer{responses: []fakeRows{
			{rows: [][]any{{"gen-f", "superseded"}}},
			{rows: [][]any{{RetentionHashID("scope", "s1")}}},
		}}
		_, err := ResolveUnfencedAnchor(context.Background(), q, "s1", "gen-d1")
		var missing *projector.DeltaBaseMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("ResolveUnfencedAnchor(pruned) err = %v, want DeltaBaseMissingError", err)
		}
	})

	t.Run("intact superseded full returns anchor", func(t *testing.T) {
		t.Parallel()
		q := &fakeQueryer{responses: []fakeRows{
			{rows: [][]any{{"gen-f", "superseded"}}},
			{rows: nil},
		}}
		id, err := ResolveUnfencedAnchor(context.Background(), q, "s1", "gen-d1")
		if err != nil || id != "gen-f" {
			t.Fatalf("ResolveUnfencedAnchor(intact superseded) = (%q, %v), want (gen-f, nil)", id, err)
		}
	})

	t.Run("missing or blank anchor fails closed with DeltaBaseMissingError", func(t *testing.T) {
		t.Parallel()
		for _, rows := range [][][]any{nil, {{"  ", "active"}}} {
			q := &fakeQueryer{responses: []fakeRows{{rows: rows}}}
			_, err := ResolveUnfencedAnchor(context.Background(), q, "s1", "gen-d1")
			var missing *projector.DeltaBaseMissingError
			if !errors.As(err, &missing) {
				t.Fatalf("ResolveUnfencedAnchor(%v) err = %v, want DeltaBaseMissingError", rows, err)
			}
		}
	})

	t.Run("query scan rows and prune probe errors wrap cleanly", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("boom")
		for _, tc := range []struct {
			name string
			resp []fakeRows
			want error
		}{
			{name: "query", resp: []fakeRows{{err: sentinel}}, want: sentinel},
			{name: "scan", resp: []fakeRows{{rows: [][]any{{"g", "active"}}, scanErr: sentinel}}, want: sentinel},
			{name: "rows", resp: []fakeRows{{rows: [][]any{{"g", "active"}}, rowsErr: sentinel}}, want: sentinel},
		} {
			q := &fakeQueryer{responses: tc.resp}
			_, err := ResolveUnfencedAnchor(context.Background(), q, "s1", "gen-d1")
			if !errors.Is(err, tc.want) {
				t.Fatalf("%s err = %v, want wrapped %v", tc.name, err, tc.want)
			}
		}
		qProbe := &fakeQueryer{responses: []fakeRows{
			{rows: [][]any{{"gen-f", "superseded"}}},
			{err: sentinel},
		}}
		_, err := ResolveUnfencedAnchor(context.Background(), qProbe, "s1", "gen-d1")
		var missing *projector.DeltaBaseMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("probe error = %v, want DeltaBaseMissingError", err)
		}
	})
}

func TestChainHelpersAndEffectiveLiveFilePathsErrors(t *testing.T) {
	t.Parallel()

	// CommitsFor / Chained / NeedsChainResolution
	if c := CommitsFor("sha-a", ""); c.Baseline != "sha-a" || c.UnionBase != "sha-a" || c.Chained() {
		t.Fatalf("CommitsFor(sha-a, '') = %+v, Chained=%v", c, c.Chained())
	}
	if c := CommitsFor("sha-b", "sha-a"); !c.Chained() {
		t.Fatalf("CommitsFor(sha-b, sha-a).Chained() = false, want true")
	}
	if (Commits{Baseline: "sha-a", UnionBase: ""}).Chained() {
		t.Fatal("empty UnionBase must not report Chained")
	}
	if !(Target{IsDelta: true, DeltaIncremental: true}).NeedsChainResolution() {
		t.Fatal("incremental delta must need chain resolution")
	}
	if !(Target{IsDelta: true, Commits: Commits{Baseline: "sha-a"}}).NeedsChainResolution() {
		t.Fatal("legacy baseline delta must need chain resolution")
	}
	if (Target{IsDelta: true}).NeedsChainResolution() || (Target{IsDelta: false, DeltaIncremental: true}).NeedsChainResolution() {
		t.Fatal("non-delta or unfenced non-incremental delta must not need chain resolution")
	}

	// Valid boundary cases
	validChain := []Link{
		{GenerationID: "f", IsDelta: false, SourceCommitSHA: "sha-f"},
		{GenerationID: "d1", IsDelta: true, SourceCommitSHA: "sha-d1"},
	}
	if !Valid(validChain, "d1", CommitsFor("sha-f", "sha-f")) {
		t.Fatal("Valid(validChain) = false, want true")
	}
	if Valid(validChain[:1], "f", Commits{}) {
		t.Fatal("len < 2 must be invalid")
	}
	maxChain := make([]Link, MaxDepth+1)
	maxChain[0] = Link{GenerationID: "f", IsDelta: false}
	for i := 1; i < len(maxChain); i++ {
		maxChain[i] = Link{GenerationID: strings.Repeat("d", i), IsDelta: true}
	}
	if !Valid(maxChain, maxChain[len(maxChain)-1].GenerationID, Commits{}) {
		t.Fatal("chain of exact MaxDepth+1 links must be valid")
	}
	overChain := append(append([]Link(nil), maxChain...), Link{GenerationID: "over", IsDelta: true})
	if Valid(overChain, "over", Commits{}) {
		t.Fatal("chain of MaxDepth+2 links must be invalid")
	}
	if Valid([]Link{{GenerationID: "f", IsDelta: true}, {GenerationID: "d1", IsDelta: true}}, "d1", Commits{}) {
		t.Fatal("delta root must be invalid")
	}
	if Valid([]Link{{GenerationID: "", IsDelta: false}, {GenerationID: "d1", IsDelta: true}}, "d1", Commits{}) {
		t.Fatal("empty root id must be invalid")
	}
	if Valid(validChain, "d1", CommitsFor("sha-other", "sha-other")) {
		t.Fatal("mismatched union base commit must be invalid")
	}
	if Valid(validChain, "wrong-target", Commits{}) {
		t.Fatal("mismatched target generation must be invalid")
	}
	if Valid([]Link{{GenerationID: "f"}, {GenerationID: ""}}, "", Commits{}) {
		t.Fatal("empty link id must be invalid")
	}
	if Valid([]Link{{GenerationID: "f"}, {GenerationID: "d1"}, {GenerationID: "d1"}}, "d1", Commits{}) {
		t.Fatal("duplicate link id must be invalid")
	}

	// EffectiveLiveFilePaths & CountAnchorFilesTouched error wrapping + happy paths
	ctx := context.Background()
	sentinel := errors.New("pg boom")
	if got, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{}, "s1", nil); err != nil || len(got) != 0 {
		t.Fatalf("EffectiveLiveFilePaths(nil) = (%v, %v), want ([], nil)", got, err)
	}
	if _, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{responses: []fakeRows{{err: sentinel}}}, "s1", []string{"f"}); !errors.Is(err, sentinel) {
		t.Fatalf("EffectiveLiveFilePaths query err = %v, want %v", err, sentinel)
	}
	if _, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"f", "file", "k", false, []byte(`{}`)}}, scanErr: sentinel}}}, "s1", []string{"f"}); !errors.Is(err, sentinel) {
		t.Fatalf("EffectiveLiveFilePaths scan err = %v, want %v", err, sentinel)
	}
	var syntaxErr *json.SyntaxError
	if _, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"f", "file", "k", false, []byte(`{bad`)}}}}}, "s1", []string{"f"}); !errors.As(err, &syntaxErr) {
		t.Fatalf("EffectiveLiveFilePaths bad json err = %v, want wrapped *json.SyntaxError", err)
	}
	if _, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"f", "file", "k", false, []byte(`{"relative_path":"a.go"}`)}}, rowsErr: sentinel}}}, "s1", []string{"f"}); !errors.Is(err, sentinel) {
		t.Fatalf("EffectiveLiveFilePaths rowsErr = %v, want %v", err, sentinel)
	}
	paths, err := EffectiveLiveFilePaths(ctx, &fakeQueryer{responses: []fakeRows{{
		rows: [][]any{
			{"f", "file", "k1", false, []byte(`{"relative_path":"b.go"}`)},
			{"f", "file", "k2", false, []byte(`{"relative_path":"a.go"}`)},
			{"f", "file", "k3", true, []byte(`{"relative_path":"gone.go"}`)},
		},
	}}}, "s1", []string{"f"})
	if err != nil || !reflect.DeepEqual(paths, []string{"a.go", "b.go"}) {
		t.Fatalf("EffectiveLiveFilePaths happy = (%v, %v), want ([a.go b.go], nil)", paths, err)
	}

	if _, err := CountAnchorFilesTouched(ctx, &fakeQueryer{responses: []fakeRows{{err: sentinel}}}, "SELECT", "s1", "f", facts.DeltaScope{}, nil); !errors.Is(err, sentinel) {
		t.Fatalf("CountAnchorFilesTouched query err = %v, want %v", err, sentinel)
	}
	if _, err := CountAnchorFilesTouched(ctx, &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"a.go"}}, scanErr: sentinel}}}, "SELECT", "s1", "f", facts.DeltaScope{}, nil); !errors.Is(err, sentinel) {
		t.Fatalf("CountAnchorFilesTouched scan err = %v, want %v", err, sentinel)
	}
	n, err := CountAnchorFilesTouched(ctx, &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"a.go"}, {"b.go"}, {""}}}}}, "SELECT", "s1", "f", facts.DeltaScope{IsDelta: true, RepoPath: "/repo"}, map[string]struct{}{"/repo/a.go": {}})
	if err != nil || n != 1 {
		t.Fatalf("CountAnchorFilesTouched happy = (%d, %v), want (1, nil)", n, err)
	}
}
