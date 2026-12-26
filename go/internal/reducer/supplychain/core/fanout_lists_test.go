// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"slices"
	"testing"
)

func TestChunkStrings(t *testing.T) {
	t.Parallel()

	if got := chunkStrings(nil, 2); got != nil {
		t.Fatalf("chunkStrings(nil, 2) = %#v, want nil", got)
	}
	if got := chunkStrings([]string{}, 2); got != nil {
		t.Fatalf("chunkStrings(empty, 2) = %#v, want nil", got)
	}
	if got := chunkStrings([]string{"a", "b"}, 0); got != nil {
		t.Fatalf("chunkStrings(2 items, 0) = %#v, want nil", got)
	}
	if got := chunkStrings([]string{"a", "b"}, -1); got != nil {
		t.Fatalf("chunkStrings(2 items, -1) = %#v, want nil", got)
	}
	got := chunkStrings([]string{"a", "b", "c", "d", "e"}, 2)
	if len(got) != 3 || !slices.Equal(got[0], []string{"a", "b"}) || !slices.Equal(got[1], []string{"c", "d"}) || !slices.Equal(got[2], []string{"e"}) {
		t.Fatalf("chunkStrings(5 items, 2) = %#v, want [[a b] [c d] [e]]", got)
	}
}
