// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion_test

import (
	"context"
	"fmt"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
)

// deltaUnionBenchTargetRow is the union target read's row for the benchmark:
// a cumulative delta (#8780) with a fence commit and a union-base commit.
func deltaUnionBenchTargetRow() []any { return []any{true, "commit-active", "commit-base"} }

// BenchmarkFactStoreLoadProjectionFactsUnion measures the Go side of one
// delta union load (#8780 no-regression): the delta's 200 rows, the target
// read, the base lookup, and a 2,000-file base, scanned, overlaid, and
// recorded. The fake queryer has no network or planner cost, so the number
// isolates scan, overlay, and decision recording.
func BenchmarkFactStoreLoadProjectionFactsUnion(b *testing.B) {
	deltaRows := [][]any{deltaUnionFactRow("delta-repo", "gen-delta-1", "repository", "repository:repo-1",
		`{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_relative_paths":["f0000.go"],"delta_deleted_relative_paths":[]}`)}
	for i := range 200 {
		rel := fmt.Sprintf("f%04d.go", i)
		deltaRows = append(deltaRows, deltaUnionFactRow("delta-"+rel, "gen-delta-1", "file", "file:repo-1:"+rel,
			`{"repo_id":"repo-1","relative_path":"`+rel+`"}`))
	}
	baseRows := [][]any{deltaUnionFactRow("base-repo", "gen-base-1", "repository", "repository:repo-1",
		`{"repo_id":"repo-1","local_path":"/repos/alpha"}`)}
	for i := range 2000 {
		rel := fmt.Sprintf("f%04d.go", i)
		baseRows = append(baseRows, deltaUnionFactRow("base-"+rel, "gen-base-1", "file", "file:repo-1:"+rel,
			`{"repo_id":"repo-1","relative_path":"`+rel+`"}`))
	}
	work := deltaUnionLoadWork("gen-delta-1")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		// #11432: stage the per-fetch statement_timeout row, then page the
		// 2,001-row base into 500-row keyset pages like listFactsPages does.
		responses := []queueFakeRows{
			{},
			{rows: deltaRows},
			{rows: [][]any{deltaUnionBenchTargetRow()}},
			{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			{},
		}
		for start := 0; start < len(baseRows); start += 500 {
			end := min(start+500, len(baseRows))
			responses = append(responses, queueFakeRows{rows: baseRows[start:end]})
		}
		db := &fakeExecQueryer{queryResponses: responses}
		if _, err := factstore.NewFactStore(db).LoadProjectionFacts(context.Background(), work); err != nil {
			b.Fatalf("LoadProjectionFacts() = %v", err)
		}
	}
}

// BenchmarkFactStoreLoadProjectionFactsFastPath measures the O(changed)
// pending-delta fast path against the same 2,000-file repository shape as
// BenchmarkFactStoreLoadProjectionFactsUnion: only the 1 changed file's facts
// (2 rows: repository + file) are loaded and metadata-checked, with zero base
// fact_records pages scanned or overlaid.
func BenchmarkFactStoreLoadProjectionFactsFastPath(b *testing.B) {
	deltaRows := [][]any{
		deltaUnionFactRow("delta-repo", "gen-delta-1", "repository", "repository:repo-1",
			`{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_incremental":true,"delta_relative_paths":["f0000.go"],"delta_deleted_relative_paths":[]}`),
		deltaUnionFactRow("delta-f0000.go", "gen-delta-1", "file", "file:repo-1:f0000.go",
			`{"repo_id":"repo-1","relative_path":"f0000.go"}`),
	}
	work := pendingDeltaLoadWork("gen-delta-1")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		responses := []queueFakeRows{
			{},
			{rows: deltaRows},
			{rows: [][]any{{true, "commit-active", "commit-base", true, "pending", "gen-active-1"}}},
			{rows: [][]any{
				{"gen-base-1", false, "superseded", "commit-base"},
				{"gen-active-1", true, "active", "commit-active"},
				{"gen-delta-1", true, "pending", "commit-new"},
			}},
			{rows: nil}, // retention probe: base intact
			{rows: [][]any{{"gen-base-1"}, {"gen-active-1"}}}, // prior-chain facts existence probe
		}
		db := &fakeExecQueryer{queryResponses: responses}
		loaded, err := factstore.NewFactStore(db).LoadProjectionFacts(context.Background(), work)
		if err != nil {
			b.Fatalf("LoadProjectionFacts(fast path) = %v", err)
		}
		if !loaded.FastPath || len(loaded.Facts) != 2 {
			b.Fatalf("loaded = (FastPath=%v, len=%d), want (true, 2)", loaded.FastPath, len(loaded.Facts))
		}
	}
}
