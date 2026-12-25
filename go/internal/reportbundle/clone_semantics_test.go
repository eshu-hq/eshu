// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reportbundle

import "testing"

func TestCopyParamsSemantics(t *testing.T) {
	if got := copyParams(nil); got == nil || len(got) != 0 {
		t.Fatalf("copyParams(nil) = %v, want non-nil empty", got)
	}
	if got := copyParams(map[string]any{}); got == nil || len(got) != 0 {
		t.Fatalf("copyParams(empty) = %v, want non-nil empty", got)
	}
	src := map[string]any{"k": "v"}
	got := copyParams(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
