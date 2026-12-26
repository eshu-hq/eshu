// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"context"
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
	rows [][]any
	err  error
	idx  int
}

func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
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

func (r *fakeRows) Err() error   { return nil }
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
}
