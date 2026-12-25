// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package interproc

import "testing"

func TestClonePortsSemantics(t *testing.T) {
	if got := clonePorts(nil); got != nil {
		t.Fatalf("clonePorts(nil) = %v, want nil", got)
	}
	if got := clonePorts([]Port{}); got != nil {
		t.Fatalf("clonePorts(empty) = %v, want nil", got)
	}
	src := []Port{{Func: "f"}}
	got := clonePorts(src)
	got[0].Func = "mutated"
	if src[0].Func != "f" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
