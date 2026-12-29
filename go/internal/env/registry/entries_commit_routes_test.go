// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import "testing"

func TestDefaultRegistryIncludesCommitRoutesPath(t *testing.T) {
	t.Parallel()

	entry, ok := Default().Lookup("ESHU_COMMIT_ROUTES_PATH")
	if !ok {
		t.Fatal("ESHU_COMMIT_ROUTES_PATH missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "api" {
		t.Fatalf("ESHU_COMMIT_ROUTES_PATH metadata = (%q, %q), want (string, api)", entry.Type, entry.Subsystem)
	}
}
