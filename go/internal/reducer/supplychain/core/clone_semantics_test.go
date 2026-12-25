// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import "testing"

func TestCloneFixedVersionBranchesSemantics(t *testing.T) {
	if got := cloneFixedVersionBranches(nil); got != nil {
		t.Fatalf("cloneFixedVersionBranches(nil) = %v, want nil", got)
	}
	if got := cloneFixedVersionBranches([]FixedVersionBranch{}); got != nil {
		t.Fatalf("cloneFixedVersionBranches(empty) = %v, want nil", got)
	}
	src := []FixedVersionBranch{{Version: "1.0"}}
	got := cloneFixedVersionBranches(src)
	got[0].Version = "mutated"
	if src[0].Version != "1.0" {
		t.Fatalf("clone mutation leaked into source: %v", src)
	}
}
