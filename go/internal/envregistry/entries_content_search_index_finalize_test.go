// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

// TestDefaultRegistryPinsContentSearchIndexFinalize pins the two knobs of the
// reducer's content search index finalizer (#9964): a default-on boolean and a
// 30s poll duration, both owned by the reducer subsystem.
func TestDefaultRegistryPinsContentSearchIndexFinalize(t *testing.T) {
	t.Parallel()

	for _, want := range []struct {
		name, def string
		varType   VarType
		valid     string
		invalid   string
	}{
		{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED", "true", VarBool, "false", "not-a-bool"},
		{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL", "30s", VarDuration, "5s", "soon"},
	} {
		entry, ok := Default().Lookup(want.name)
		if !ok {
			t.Fatalf("%s missing from default registry", want.name)
		}
		if entry.Type != want.varType || entry.Default != want.def || entry.Subsystem != "reducer" || entry.Deprecated {
			t.Errorf("%s = type %q default %q subsystem %q deprecated %t; want %q %q reducer active",
				want.name, entry.Type, entry.Default, entry.Subsystem, entry.Deprecated, want.varType, want.def)
		}
		if findings := Default().Validate(map[string]string{want.name: want.valid}, true); len(findings) != 0 {
			t.Errorf("%s=%s rejected: %+v", want.name, want.valid, findings)
		}
		if findings := Default().Validate(map[string]string{want.name: want.invalid}, true); len(findings) == 0 {
			t.Errorf("%s=%s accepted; want a validation finding", want.name, want.invalid)
		}
	}
}
