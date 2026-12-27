// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

func TestExactCodeGraphEnvVarsRegistered(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"ESHU_GO_TYPES_ENABLED", "ESHU_SCIP_ARTIFACT_PATHS"} {
		entry, ok := Default().Lookup(name)
		if !ok {
			t.Fatalf("%s missing from envregistry", name)
		}
		if entry.Subsystem != "collector" {
			t.Fatalf("%s subsystem = %q, want collector", name, entry.Subsystem)
		}
	}
}
