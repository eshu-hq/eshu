// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"reflect"
	"testing"
)

// TestCollisionsOfListsCollisionsSortedByDirThenFile pins the Wave 2 migration
// of collisionsOf from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): collisions must come out ordered by
// directory, then file, regardless of map iteration order.
func TestCollisionsOfListsCollisionsSortedByDirThenFile(t *testing.T) {
	t.Parallel()

	snap := snapshot{
		qualifying: map[string]map[string]struct{}{
			"zdir": {"sub_b.go": {}, "sub_a.go": {}, "clean.go": {}},
			"adir": {"sub_x.go": {}, "unrelated.go": {}},
		},
		subpackages: map[string][]string{
			"zdir": {"sub"},
			"adir": {"sub"},
		},
	}

	got := collisionsOf(snap)
	want := []collision{
		{dir: "adir", file: "sub_x.go", sub: "sub"},
		{dir: "zdir", file: "sub_a.go", sub: "sub"},
		{dir: "zdir", file: "sub_b.go", sub: "sub"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collisionsOf = %+v, want %+v", got, want)
	}
}

// TestCollisionsOfEmptySnapshotReturnsNothing pins the empty-map behavior of
// the migrated call: no qualifying directories means no collisions.
func TestCollisionsOfEmptySnapshotReturnsNothing(t *testing.T) {
	t.Parallel()

	if got := collisionsOf(snapshot{}); len(got) != 0 {
		t.Fatalf("collisionsOf(empty) = %+v, want nothing", got)
	}
}
