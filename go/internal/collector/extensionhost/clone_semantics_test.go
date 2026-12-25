// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import "testing"

func TestCloneConfigSemantics(t *testing.T) {
	if got := cloneConfig(nil); got != nil {
		t.Fatalf("cloneConfig(nil) = %v, want nil", got)
	}
	if got := cloneConfig(map[string]any{}); got != nil {
		t.Fatalf("cloneConfig(empty) = %v, want nil", got)
	}
	src := map[string]any{"k": "v"}
	got := cloneConfig(src)
	got["k"] = "mutated"
	if src["k"] != "v" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
