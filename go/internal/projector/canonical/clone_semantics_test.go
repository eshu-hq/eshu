// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import "testing"

func TestCloneStringSliceSemantics(t *testing.T) {
	if got := cloneStringSlice(nil); got != nil {
		t.Fatalf("cloneStringSlice(nil) = %v, want nil", got)
	}
	if got := cloneStringSlice([]string{}); got != nil {
		t.Fatalf("cloneStringSlice(empty) = %v, want nil", got)
	}
	src := []string{"a"}
	got := cloneStringSlice(src)
	got[0] = "mutated"
	if src[0] != "a" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
