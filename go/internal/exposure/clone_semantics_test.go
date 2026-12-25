// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import "testing"

func TestCloneStringsSemantics(t *testing.T) {
	if got := cloneStrings(nil); got != nil {
		t.Fatalf("cloneStrings(nil) = %v, want nil", got)
	}
	if got := cloneStrings([]string{}); got != nil {
		t.Fatalf("cloneStrings(empty) = %v, want nil", got)
	}
	src := []string{"a"}
	got := cloneStrings(src)
	got[0] = "mutated"
	if src[0] != "a" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

func TestClonePredicatesSemantics(t *testing.T) {
	if got := clonePredicates(nil); got != nil {
		t.Fatalf("clonePredicates(nil) = %v, want nil", got)
	}
	if got := clonePredicates([]SinkPredicate{}); got != nil {
		t.Fatalf("clonePredicates(empty) = %v, want nil", got)
	}
	src := []SinkPredicate{{Key: "k", Value: "v"}}
	got := clonePredicates(src)
	got[0].Value = "mutated"
	if src[0].Value != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
