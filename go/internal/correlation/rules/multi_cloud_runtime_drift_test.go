// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import "testing"

func TestMultiCloudRuntimeDriftRulePackValidates(t *testing.T) {
	t.Parallel()

	p := MultiCloudRuntimeDriftRulePack()
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	if p.Metadata.Name != MultiCloudRuntimeDriftPackName {
		t.Fatalf("pack.Metadata.Name = %q, want %q", p.Metadata.Name, MultiCloudRuntimeDriftPackName)
	}
}
