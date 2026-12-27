// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import "testing"

func TestSubmodulePinStableIDMatchesCanonicalIdentity(t *testing.T) {
	t.Parallel()

	got := SubmodulePinStableID("repo:parent", "vendor/libfoo")
	want := StableID(SubmodulePinFactKind, map[string]any{
		"parent_repo_id": "repo:parent",
		"submodule_path": "vendor/libfoo",
	})
	if got != want {
		t.Fatalf("SubmodulePinStableID() = %q, want %q", got, want)
	}
	if other := SubmodulePinStableID("repo:parent", "vendor/libbar"); other == got {
		t.Fatalf("distinct submodule paths collided on %q", got)
	}
	if other := SubmodulePinStableID("repo:other", "vendor/libfoo"); other == got {
		t.Fatalf("distinct parent repos collided on %q", got)
	}
}
