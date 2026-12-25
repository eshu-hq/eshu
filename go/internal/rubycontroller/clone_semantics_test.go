// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rubycontroller

import "testing"

func TestCloneChainSemantics(t *testing.T) {
	if got := cloneChain(nil); got != nil {
		t.Fatalf("cloneChain(nil) = %v, want nil", got)
	}
	if got := cloneChain([]string{}); got != nil {
		t.Fatalf("cloneChain(empty) = %v, want nil", got)
	}
	src := []string{"a"}
	got := cloneChain(src)
	got[0] = "mutated"
	if src[0] != "a" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
