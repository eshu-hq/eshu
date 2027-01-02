// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import "testing"

func TestAWSCloudRuntimeDriftRulePackValidates(t *testing.T) {
	t.Parallel()

	p := AWSCloudRuntimeDriftRulePack()
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	if p.Metadata.Name != AWSCloudRuntimeDriftPackName {
		t.Fatalf("pack.Metadata.Name = %q, want %q", p.Metadata.Name, AWSCloudRuntimeDriftPackName)
	}
}
