// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestMergeBlastRadiusRowsKeepsDistinctRepoIDsWithSameShortName proves the
// #12676 fix: two distinct repositories sharing a short display name
// (org-a/shared-svc vs org-b/shared-svc) survive the merge as two rows.
// Deduping by repo name alone collapses one of them away.
func TestMergeBlastRadiusRowsKeepsDistinctRepoIDsWithSameShortName(t *testing.T) {
	t.Parallel()

	in := []map[string]any{
		{"repo": "shared-svc", "repo_id": "repo-org-a-1", "hops": int64(1)},
		{"repo": "shared-svc", "repo_id": "repo-org-b-2", "hops": int64(2)},
	}
	got := mergeBlastRadiusRows(in)
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2 (distinct repo_ids must survive): %#v", len(got), got)
	}
	if querycontract.StringVal(got[0], "repo_id") != "repo-org-a-1" ||
		querycontract.StringVal(got[1], "repo_id") != "repo-org-b-2" {
		t.Fatalf("rows collapsed or reordered: %#v", got)
	}
}

// TestMergeBlastRadiusRowsSameRepoIDDedupsMinHop proves the same repository
// observed by two reads (same repo_id) still collapses to one row at the
// minimum hop, keeping first-seen metadata and filling gaps from later rows.
func TestMergeBlastRadiusRowsSameRepoIDDedupsMinHop(t *testing.T) {
	t.Parallel()

	in := []map[string]any{
		{"repo": "shared-svc", "repo_id": "repo-org-a-1", "hops": int64(3)},
		{"repo": "shared-svc", "repo_id": "repo-org-a-1", "hops": int64(1), "claim": "c-a"},
	}
	got := mergeBlastRadiusRows(in)
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1: %#v", len(got), got)
	}
	if querycontract.IntVal(got[0], "hops") != 1 {
		t.Fatalf("hops = %d, want min-hop 1: %#v", querycontract.IntVal(got[0], "hops"), got[0])
	}
	if querycontract.StringVal(got[0], "repo_id") != "repo-org-a-1" {
		t.Fatalf("lost first-seen repo_id: %#v", got[0])
	}
	if querycontract.StringVal(got[0], "claim") != "c-a" {
		t.Fatalf("claim from later row not filled: %#v", got[0])
	}
}

// TestMergeBlastRadiusRowsEmptyRepoIDFallsBackToName proves rows without a
// repo_id dedup by repo name: two nameless same-named rows collapse, and a
// nameless row never forks a duplicate beside the same-named identified row.
func TestMergeBlastRadiusRowsEmptyRepoIDFallsBackToName(t *testing.T) {
	t.Parallel()

	in := []map[string]any{
		{"repo": "legacy", "hops": int64(2)},
		{"repo": "legacy", "hops": int64(1)},
		{"repo": "mixed", "repo_id": "repo-mixed", "hops": int64(3)},
		{"repo": "mixed", "hops": int64(1)},
	}
	got := mergeBlastRadiusRows(in)
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2: %#v", len(got), got)
	}
	byName := map[string]map[string]any{}
	for _, row := range got {
		byName[querycontract.StringVal(row, "repo")] = row
	}
	if querycontract.IntVal(byName["legacy"], "hops") != 1 {
		t.Fatalf("legacy = %#v, want min-hop 1", byName["legacy"])
	}
	mixed := byName["mixed"]
	if querycontract.IntVal(mixed, "hops") != 1 {
		t.Fatalf("mixed = %#v, want min-hop 1", mixed)
	}
	if querycontract.StringVal(mixed, "repo_id") != "repo-mixed" {
		t.Fatalf("mixed lost its repo_id to the nameless row: %#v", mixed)
	}
}

// TestMergeBlastRadiusRowsTieBreaksOnRepoID proves deterministic ordering when
// repo names match: same hops and same name sort by repo_id, and repeated
// merges produce the same order.
func TestMergeBlastRadiusRowsTieBreaksOnRepoID(t *testing.T) {
	t.Parallel()

	in := []map[string]any{
		{"repo": "shared-svc", "repo_id": "repo-org-b-2", "hops": int64(1)},
		{"repo": "shared-svc", "repo_id": "repo-org-a-1", "hops": int64(1)},
	}
	first := mergeBlastRadiusRows(in)
	second := mergeBlastRadiusRows([]map[string]any{in[1], in[0]})
	for i, got := range [][]map[string]any{first, second} {
		if len(got) != 2 {
			t.Fatalf("merge %d: got %d rows, want 2: %#v", i, len(got), got)
		}
		if querycontract.StringVal(got[0], "repo_id") != "repo-org-a-1" ||
			querycontract.StringVal(got[1], "repo_id") != "repo-org-b-2" {
			t.Fatalf("merge %d not ordered by repo_id tie-break: %#v", i, got)
		}
	}
}
