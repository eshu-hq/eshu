// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"
)

// TestDistinctUIDsReturnsSortedDedupedCandidates pins the Wave 2 migration of
// the topology builders (bridges_aws.go, build.go, edges.go, handler.go,
// observation.go, syncs.go) from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): distinctUIDs must deduplicate by UID and
// return candidates in ascending UID order regardless of input order.
func TestDistinctUIDsReturnsSortedDedupedCandidates(t *testing.T) {
	t.Parallel()

	in := []awsCandidate{
		{uid: "c", resourceType: "aws"},
		{uid: "a", resourceType: "aws"},
		{uid: "b", resourceType: "aws"},
		{uid: "a", resourceType: "aws"},
	}

	got := distinctUIDs(in)
	if len(got) != 3 {
		t.Fatalf("distinctUIDs returned %d candidates, want 3", len(got))
	}
	for i, want := range []string{"a", "b", "c"} {
		if got[i].uid != want {
			t.Fatalf("distinctUIDs[%d].uid = %q, want %q (full: %+v)", i, got[i].uid, want, got)
		}
	}
}

// TestDistinctUIDsEmptyInputReturnsNothing pins the empty-input behavior of
// the migrated call: no candidates means no output rows.
func TestDistinctUIDsEmptyInputReturnsNothing(t *testing.T) {
	t.Parallel()

	if got := distinctUIDs(nil); len(got) != 0 {
		t.Fatalf("distinctUIDs(nil) = %+v, want empty", got)
	}
}
