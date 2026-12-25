// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package jsdataflow

import "testing"

func TestClonePartsSemantics(t *testing.T) {
	if got := cloneParts(nil); got != nil {
		t.Fatalf("cloneParts(nil) = %v, want nil", got)
	}
	if got := cloneParts([]string{}); got != nil {
		t.Fatalf("cloneParts(empty) = %v, want nil", got)
	}
	src := []string{"a"}
	got := cloneParts(src)
	got[0] = "mutated"
	if src[0] != "a" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
