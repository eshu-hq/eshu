// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func TestMultiCloudRuntimeDriftRulePackValidates(t *testing.T) {
	t.Parallel()

	p := MultiCloudRuntimeDriftRulePack()
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
	if p.Metadata.Name != MultiCloudRuntimeDriftPackName {
		t.Fatalf("pack.Metadata.Name = %q, want %q", p.Metadata.Name, MultiCloudRuntimeDriftPackName)
	}

	var admit *pack.Rule
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindAdmit {
			admit = &p.Rules[i]
			break
		}
	}
	if admit == nil || admit.GroupBy == nil || admit.GroupBy.StableID == nil {
		t.Fatalf("multi_cloud_runtime_drift admit rule missing finding_axis-aware stable_id group_by: %+v", admit)
	}
	if admit.GroupBy.StableID.Namespace != "multi_cloud_runtime_drift_group" {
		t.Fatalf("admit group_by namespace = %q, want multi_cloud_runtime_drift_group", admit.GroupBy.StableID.Namespace)
	}
	if len(admit.GroupBy.StableID.Parts) != 2 {
		t.Fatalf("admit group_by parts len = %d, want 2 (key + finding_axis)", len(admit.GroupBy.StableID.Parts))
	}
}
