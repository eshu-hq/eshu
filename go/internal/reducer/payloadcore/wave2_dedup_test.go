// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"slices"
	"testing"
)

// TestSortedKeysReturnsKeysInAscendingOrder pins the Wave 2 migration of
// SortedKeys to slices.Sorted(maps.Keys(...)): keys collected in map
// iteration order must come out sorted.
func TestSortedKeysReturnsKeysInAscendingOrder(t *testing.T) {
	t.Parallel()

	got := SortedKeys(map[string]struct{}{"zebra": {}, "apple": {}, "mango": {}})
	want := []string{"apple", "mango", "zebra"}
	if !slices.Equal(got, want) {
		t.Fatalf("SortedKeys = %q, want %q", got, want)
	}
}

// TestSortedKeysEmptyAndNilMapsReturnNil pins the empty-vs-nil behavior of
// the migrated call: like the old hand-rolled helper, empty and nil sets
// stay nil rather than becoming empty non-nil slices.
func TestSortedKeysEmptyAndNilMapsReturnNil(t *testing.T) {
	t.Parallel()

	if got := SortedKeys(map[string]struct{}{}); got != nil {
		t.Fatalf("SortedKeys(empty) = %#v, want nil", got)
	}
	if got := SortedKeys(nil); got != nil {
		t.Fatalf("SortedKeys(nil) = %#v, want nil", got)
	}
}
