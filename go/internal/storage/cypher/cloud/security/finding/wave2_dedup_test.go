// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"reflect"
	"testing"
)

// TestChunkStringsSplitsOnBoundaries pins the Wave 2 migration of
// chunkStrings to slices.Collect(slices.Chunk(...)): full batches and a
// short final batch must preserve every element in order.
func TestChunkStringsSplitsOnBoundaries(t *testing.T) {
	t.Parallel()

	got := chunkStrings([]string{"a", "b", "c", "d", "e"}, 2)
	want := [][]string{{"a", "b"}, {"c", "d"}, {"e"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chunkStrings(5 items, size 2) = %v, want %v", got, want)
	}

	got = chunkStrings([]string{"a", "b", "c", "d"}, 2)
	want = [][]string{{"a", "b"}, {"c", "d"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("chunkStrings(4 items, size 2) = %v, want %v", got, want)
	}
}

// TestChunkStringsRejectsEmptyAndNonPositiveSizes pins the guard the
// migration added alongside the slices.Chunk switch: empty input and
// non-positive batch sizes return nil instead of looping forever (the old
// hand-rolled loop with size 0) or panicking inside slices.Chunk.
func TestChunkStringsRejectsEmptyAndNonPositiveSizes(t *testing.T) {
	t.Parallel()

	if got := chunkStrings(nil, 2); got != nil {
		t.Fatalf("chunkStrings(nil, 2) = %v, want nil", got)
	}
	if got := chunkStrings([]string{"a"}, 0); got != nil {
		t.Fatalf("chunkStrings(size 0) = %v, want nil", got)
	}
	if got := chunkStrings([]string{"a", "b"}, -1); got != nil {
		t.Fatalf("chunkStrings(negative size) = %v, want nil", got)
	}
}
