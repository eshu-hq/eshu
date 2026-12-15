// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import "testing"

// TestDefaultRegistryPinsAWSCarryForwardMaxAge pins the registered contract of
// ESHU_AWS_CARRY_FORWARD_MAX_AGE (eshu-hq/eshu#12471): a duration owned by the
// collector-component-extension subsystem whose documented default is 72h. The
// aws worker reads the same default, so a drift here would document a bound the
// runtime does not apply.
func TestDefaultRegistryPinsAWSCarryForwardMaxAge(t *testing.T) {
	t.Parallel()
	const name = "ESHU_AWS_CARRY_FORWARD_MAX_AGE"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarDuration {
		t.Errorf("%s type = %q, want %q", name, entry.Type, VarDuration)
	}
	if entry.Default != "72h" {
		t.Errorf("%s default = %q, want 72h", name, entry.Default)
	}
	if entry.Subsystem != "collector-component-extension" {
		t.Errorf("%s subsystem = %q, want collector-component-extension", name, entry.Subsystem)
	}
	if entry.Deprecated {
		t.Errorf("%s is deprecated, want active", name)
	}
	if findings := Default().Validate(map[string]string{name: "72h"}, true); len(findings) != 0 {
		t.Errorf("registered value 72h rejected: %+v", findings)
	}
}

// TestDefaultRegistryPinsExtensionMaxExecutionDuration pins the registered
// contract of ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION (#12854): a
// duration owned by collector-component-extension with a 30m default.
func TestDefaultRegistryPinsExtensionMaxExecutionDuration(t *testing.T) {
	t.Parallel()
	const name = "ESHU_COMPONENT_COLLECTOR_MAX_EXECUTION_DURATION"
	entry, ok := Default().Lookup(name)
	if !ok {
		t.Fatalf("%s missing from default registry", name)
	}
	if entry.Type != VarDuration {
		t.Errorf("%s type = %q, want %q", name, entry.Type, VarDuration)
	}
	if entry.Default != "30m" {
		t.Errorf("%s default = %q, want 30m", name, entry.Default)
	}
	if entry.Subsystem != "collector-component-extension" {
		t.Errorf("%s subsystem = %q, want collector-component-extension", name, entry.Subsystem)
	}
	if entry.Deprecated {
		t.Errorf("%s is deprecated, want active", name)
	}
	if findings := Default().Validate(map[string]string{name: "30m"}, true); len(findings) != 0 {
		t.Errorf("registered value 30m rejected: %+v", findings)
	}
}
