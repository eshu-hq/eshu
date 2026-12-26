// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

func TestDefaultRegistryIncludesGitSatelliteBinary(t *testing.T) {
	t.Parallel()

	entry, ok := Default().Lookup("ESHU_COLLECTOR_GIT_SATELLITE_BINARY")
	if !ok {
		t.Fatal("ESHU_COLLECTOR_GIT_SATELLITE_BINARY missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "runtime" {
		t.Fatalf("ESHU_COLLECTOR_GIT_SATELLITE_BINARY metadata = (%q, %q), want (string, runtime)", entry.Type, entry.Subsystem)
	}
}
