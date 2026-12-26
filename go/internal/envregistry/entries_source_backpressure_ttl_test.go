// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"strings"
	"testing"
)

// TestDefaultRegistryPinsSourceBackpressureSignalCacheTTL pins the #13183 QA
// soak-proven 5s recommendation and <= TTL staleness bound for
// ESHU_SOURCE_BACKPRESSURE_SIGNAL_CACHE_TTL while verifying no code default
// is imposed and duration validation accepts 5s and rejects malformed input.
func TestDefaultRegistryPinsSourceBackpressureSignalCacheTTL(t *testing.T) {
	t.Parallel()

	const name = "ESHU_SOURCE_BACKPRESSURE_SIGNAL_CACHE_TTL"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarDuration || entry.Default != "" || entry.Subsystem != "reducer" || entry.Deprecated {
		t.Errorf("%s = type %q default %q subsystem %q deprecated %t; want duration empty-default reducer active",
			name, entry.Type, entry.Default, entry.Subsystem, entry.Deprecated)
	}
	for _, wantSubstr := range []string{"5s", "staleness <= TTL", "60-minute QA armed soak", "No code default"} {
		if !strings.Contains(entry.Description, wantSubstr) {
			t.Errorf("%s description missing %q: %q", name, wantSubstr, entry.Description)
		}
	}
	if findings := Default().Validate(map[string]string{name: "5s"}, true); len(findings) != 0 {
		t.Errorf("%s=5s rejected: %+v", name, findings)
	}
	if findings := Default().Validate(map[string]string{name: "not-a-duration"}, true); len(findings) == 0 {
		t.Errorf("%s=not-a-duration accepted; want a validation finding", name)
	}
}
