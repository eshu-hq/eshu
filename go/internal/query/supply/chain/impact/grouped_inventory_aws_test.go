// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

// TestGroupedInventoryAWSLegPinsBucketColumnAndGuards pins the #12341 leg
// contract against the leg and filter-CTE variables themselves: the grouped
// leg buckets by the deployment account id (never the owning registry),
// admits only ECS running-task deployment evidence (never ECR registry
// inventory), and keeps its own tombstone, active-generation, and scope-id
// grant ($19) guards; the runtime-filter arm carries the same account match
// under the scope-id grant (%[5]s) so bucket==filter parity holds.
func TestGroupedInventoryAWSLegPinsBucketColumnAndGuards(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"'aws_image_reference'",
		"BTRIM(ref_fact.payload->>'account_id') AS dim_id",
		"ref_fact.payload->>'service_kind' = 'ecs'",
		"ref_fact.is_tombstone = FALSE",
		"ref_generation.status = 'active'",
		"ref_fact.scope_id = ANY($19::text[])",
		"NULLIF(BTRIM(ref_fact.payload->>'manifest_digest'), '')",
		"NULLIF(BTRIM(ref_fact.payload->>'image_digest'), '')",
	} {
		if !strings.Contains(groupedInventoryAWSImageReferenceEnvLeg, want) {
			t.Fatalf("grouped AWS leg missing %q", want)
		}
	}
	if strings.Contains(groupedInventoryAWSImageReferenceEnvLeg, "registry_id') AS dim_id") {
		t.Fatalf("grouped AWS leg must bucket by account_id, never registry_id")
	}
	for _, want := range []string{
		"runtime_aws_environment_matches AS MATERIALIZED",
		"aws_fact.fact_kind = 'aws_image_reference'",
		"aws_fact.payload->>'service_kind' = 'ecs'",
		"aws_fact.is_tombstone = FALSE",
		"aws_generation.status = 'active'",
		"BTRIM(aws_fact.payload->>'account_id') = BTRIM(%[3]s)",
		"aws_fact.scope_id = ANY(%[5]s::text[])",
	} {
		if !strings.Contains(supplyChainAWSFilterEnvironmentMatchesCTESQL, want) {
			t.Fatalf("AWS filter matches CTE missing %q", want)
		}
	}
}
