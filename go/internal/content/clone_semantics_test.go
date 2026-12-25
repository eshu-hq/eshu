// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import "testing"

func TestCloneStringMapSemantics(t *testing.T) {
	if got := cloneStringMap(nil); got != nil {
		t.Fatalf("cloneStringMap(nil) = %v, want nil", got)
	}
	if got := cloneStringMap(map[string]string{}); got == nil || len(got) != 0 {
		t.Fatalf("cloneStringMap(empty) = %v, want non-nil empty", got)
	}
	src := map[string]string{"k": "v"}
	got := cloneStringMap(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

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
