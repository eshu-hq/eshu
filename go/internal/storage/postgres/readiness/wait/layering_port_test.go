// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait

import (
	"testing"

	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReadinessWaitStoreSatisfiesLayer0Ledger(t *testing.T) {
	t.Parallel()

	var _ crossscopecontract.ReadinessWaitLedger[reducercontract.Domain] = Store{}
}

// TestReadinessWaitUsesLayer0DomainPort pins the Wave 1A inversion: the
// producer domains the wait store embeds resolve to the identical Layer 0
// definitions.
func TestReadinessWaitUsesLayer0DomainPort(t *testing.T) {
	t.Parallel()

	if contractdomain.DomainIAMCanPerformMaterialization != "iam_can_perform_materialization" {
		t.Fatalf("DomainIAMCanPerformMaterialization = %q", contractdomain.DomainIAMCanPerformMaterialization)
	}
	if contractdomain.DomainWorkloadCloudRelationshipMaterialization != "workload_cloud_relationship_materialization" {
		t.Fatalf("DomainWorkloadCloudRelationshipMaterialization = %q", contractdomain.DomainWorkloadCloudRelationshipMaterialization)
	}
}
