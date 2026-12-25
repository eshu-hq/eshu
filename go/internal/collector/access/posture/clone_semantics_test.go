// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import "testing"

func TestCloneAnyMapSemantics(t *testing.T) {
	if got := cloneAnyMap(nil); got != nil {
		t.Fatalf("cloneAnyMap(nil) = %v, want nil", got)
	}
	if got := cloneAnyMap(map[string]any{}); got != nil {
		t.Fatalf("cloneAnyMap(empty) = %v, want nil", got)
	}
	src := map[string]any{"k": "v"}
	got := cloneAnyMap(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
