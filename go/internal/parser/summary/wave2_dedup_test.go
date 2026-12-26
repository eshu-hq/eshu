// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package summary

import (
	"reflect"
	"testing"
)

// TestUpsertReturnsRecomputedIDsInSortedOrder pins the Wave 2 migration of
// Store.Upsert from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): the recomputed IDs come out sorted
// regardless of map iteration order, identically on every fresh store.
func TestUpsertReturnsRecomputedIDsInSortedOrder(t *testing.T) {
	t.Parallel()

	want := []FunctionID{id("a"), id("b"), id("c"), id("d"), id("e"), id("f"), id("g"), id("h")}
	for i := 0; i < 25; i++ {
		s := NewStore()
		updates := map[FunctionID]Effects{
			id("h"): {ParamToReturn: []int{0}},
			id("g"): {ParamToReturn: []int{0}},
			id("f"): {ParamToReturn: []int{0}},
			id("e"): {ParamToReturn: []int{0}},
			id("d"): {ParamToReturn: []int{0}},
			id("c"): {ParamToReturn: []int{0}},
			id("b"): {ParamToReturn: []int{0}},
			id("a"): {ParamToReturn: []int{0}},
		}
		if got := s.Upsert(updates); !reflect.DeepEqual(got, want) {
			t.Fatalf("run %d: Upsert = %v, want %v", i, got, want)
		}
	}
}

// TestUpsertEmptyUpdatesRecomputesNothing pins the empty-map behavior of the
// migrated call: no updates means nothing is recomputed.
func TestUpsertEmptyUpdatesRecomputesNothing(t *testing.T) {
	t.Parallel()

	s := NewStore()
	if got := s.Upsert(nil); got != nil {
		t.Fatalf("Upsert(nil) = %v, want nil", got)
	}
}
