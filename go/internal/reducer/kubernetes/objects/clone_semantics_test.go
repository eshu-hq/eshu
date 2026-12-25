// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import "testing"

func TestCopyLabelsSemantics(t *testing.T) {
	if got := copyLabels(nil); got != nil {
		t.Fatalf("copyLabels(nil) = %v, want nil", got)
	}
	if got := copyLabels(map[string]string{}); got != nil {
		t.Fatalf("copyLabels(empty) = %v, want nil", got)
	}
	src := map[string]string{"k": "v"}
	got := copyLabels(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
