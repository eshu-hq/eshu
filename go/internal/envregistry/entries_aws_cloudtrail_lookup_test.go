// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

// TestDefaultRegistryPinsAWSCloudTrailLookupEnabled pins the registered
// contract of ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED (Arbiter Ruling 4,
// eshu-hq/eshu#12858): a default-off boolean owned by the
// collector-component-extension subsystem.
func TestDefaultRegistryPinsAWSCloudTrailLookupEnabled(t *testing.T) {
	t.Parallel()
	const name = "ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarBool {
		t.Errorf("%s type = %q, want %q", name, entry.Type, VarBool)
	}
	if entry.Default != "false" {
		t.Errorf("%s default = %q, want false", name, entry.Default)
	}
	if entry.Subsystem != "collector-component-extension" {
		t.Errorf("%s subsystem = %q, want collector-component-extension", name, entry.Subsystem)
	}
	if entry.Deprecated {
		t.Errorf("%s is deprecated, want active", name)
	}
	if findings := Default().Validate(map[string]string{name: "false"}, true); len(findings) != 0 {
		t.Errorf("registered value false rejected: %+v", findings)
	}
	if findings := Default().Validate(map[string]string{name: "true"}, true); len(findings) != 0 {
		t.Errorf("registered value true rejected: %+v", findings)
	}
	if findings := Default().Validate(map[string]string{name: "not-a-bool"}, true); len(findings) == 0 {
		t.Errorf("invalid bool accepted; want validation finding")
	}
}
