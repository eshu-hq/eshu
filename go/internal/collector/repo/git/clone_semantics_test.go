// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import "testing"

func TestCloneIntMapSemantics(t *testing.T) {
	if got := cloneIntMap(nil); got != nil {
		t.Fatalf("cloneIntMap(nil) = %v, want nil", got)
	}
	if got := cloneIntMap(map[string]int{}); got != nil {
		t.Fatalf("cloneIntMap(empty) = %v, want nil", got)
	}
	src := map[string]int{"k": 1}
	got := cloneIntMap(src)
	got["k"] = 9
	if src["k"] != 1 {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

func TestCloneGitRefsSemantics(t *testing.T) {
	if got := cloneGitRefs(nil); got != nil {
		t.Fatalf("cloneGitRefs(nil) = %v, want nil", got)
	}
	if got := cloneGitRefs([]GitRef{}); got != nil {
		t.Fatalf("cloneGitRefs(empty) = %v, want nil", got)
	}
	src := []GitRef{{Name: "main"}}
	got := cloneGitRefs(src)
	got[0].Name = "mutated"
	if src[0].Name != "main" {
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
