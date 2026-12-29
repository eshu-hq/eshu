// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13121 disposable PostgreSQL 18 domain-family partition-pruning proof: cloud-inventory and AWS drift reads stay pruned to fact_records_cloud_infra on the post-524 layout, with pre-524 NULL-domain-family parity; bridges ESHU_AWS_DRIFT_ARN_PROOF_DSN onto ESHU_POSTGRES_DSN and runs in an isolated schema; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_POSTGRES_DISPOSABLE

import "testing"

// TestCloudInventoryAndAWSDriftDomainFamilyLiveProof13121 runs the #13121
// domain-family partition-pruning proof: cloud-inventory and AWS drift reads
// stay pruned to fact_records_cloud_infra after the migration 524
// partitioning, with pre-524 NULL-domain-family parity. The proof helper
// lives in inventory_drift_domain_family_live_helpers_test.go and reads the
// root cloud-inventory queries, so it stays in package postgres while the
// drift-only ARN proof lives in aws/drift.
func TestCloudInventoryAndAWSDriftDomainFamilyLiveProof13121(t *testing.T) {
	runCloudInventoryAndAWSDriftDomainFamilyLiveProof13121(t)
}
