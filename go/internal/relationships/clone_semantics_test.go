// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "testing"

func TestCloneDetailsSemantics(t *testing.T) {
	if got := cloneDetails(nil); got == nil || len(got) != 0 {
		t.Fatalf("cloneDetails(nil) = %v, want non-nil empty", got)
	}
	if got := cloneDetails(map[string]any{}); got == nil || len(got) != 0 {
		t.Fatalf("cloneDetails(empty) = %v, want non-nil empty", got)
	}
	src := map[string]any{"k": "v"}
	got := cloneDetails(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}

func TestCoalesceNoTrim(t *testing.T) {
	if got := coalesce("", "fallback"); got != "fallback" {
		t.Fatalf("empty: got %q", got)
	}
	if got := coalesce("x", "fallback"); got != "x" {
		t.Fatalf("value: got %q", got)
	}
	if got := coalesce(" ", "fallback"); got != " " {
		t.Fatalf("space must not be trimmed: got %q", got)
	}
}
