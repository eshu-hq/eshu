// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestUniqueSortedStringsIdempotent pins the normalizer's fixpoint: a second
// pass over an already-normalized value changes nothing. Reducer kernels call
// this helper on every generation, including re-projections of already
// reduced rows, so a non-idempotent normalizer would drift the projection on
// every retry.
func TestUniqueSortedStringsIdempotent(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		values := rapid.SliceOf(rapid.String()).Draw(t, "values")
		once := UniqueSortedStrings(values)
		twice := UniqueSortedStrings(once)
		if !slices.Equal(once, twice) {
			t.Fatalf("UniqueSortedStrings not idempotent:\nfirst:  %q\nsecond: %q", once, twice)
		}
	})
}

// TestUniqueSortedStringsPermutationInvariant pins set semantics: the output
// depends only on the input's trimmed non-empty members, never on their
// arrival order. Facts reach the reducer in worker-dependent order, so an
// order-sensitive normalizer would project different rows for the same
// generation. rapid.Permutation enumerates the order axis; the sortedness and
// membership assertions below prove the same output for every permutation,
// not just the drawn one.
func TestUniqueSortedStringsPermutationInvariant(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		values := rapid.SliceOf(rapid.String()).Draw(t, "values")
		want := UniqueSortedStrings(values)
		permuted := rapid.Permutation(values).Draw(t, "permuted")
		if got := UniqueSortedStrings(permuted); !slices.Equal(got, want) {
			t.Fatalf("UniqueSortedStrings order-sensitive:\ninput: %q\npermuted: %q\nwant: %q\ngot: %q",
				values, permuted, want, got)
		}
		if !slices.IsSorted(want) {
			t.Fatalf("UniqueSortedStrings output not sorted: %q", want)
		}
		members := make(map[string]struct{}, len(values))
		for _, value := range values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				members[trimmed] = struct{}{}
			}
		}
		if len(want) != len(members) {
			t.Fatalf("UniqueSortedStrings dropped or duplicated members: input %q -> %q", values, want)
		}
		for _, value := range want {
			if _, ok := members[value]; !ok {
				t.Fatalf("UniqueSortedStrings invented member %q from input %q", value, values)
			}
		}
	})
}
