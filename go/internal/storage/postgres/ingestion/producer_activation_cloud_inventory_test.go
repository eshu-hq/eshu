// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
)

func TestProducerSettleReopensCloudInventoryAdmissionOnStateAndConfigActivation12419(t *testing.T) {
	t.Parallel()

	// cloud_inventory_admission MUST NOT be in ungated whole-corpus
	// CrossScopeCorrelationReopenDomains() (repo maintenance passes must never
	// reopen the fleet's cloud_inventory_admission items or trip #6887 retract
	// fences); it reopens solely through targeted producer activation.
	domains := CrossScopeCorrelationReopenDomains()
	if slices.Contains(domains, string(reducer.DomainCloudInventoryAdmission)) {
		t.Fatalf("CrossScopeCorrelationReopenDomains() = %v, must exclude cloud_inventory_admission", domains)
	}

	const admissionWorkItemID = "admission-item-aws-ec2/cloud_inventory_admission"

	t.Run("terraform_state_resource activation reopens both drift and cloud_inventory_admission", func(t *testing.T) {
		t.Parallel()
		work := driftLegObligation(driftLegStateScope, driftLegStateGen)
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID,
			obligation:       work,
			dependentsByDom: map[string][]string{
				string(reducer.DomainAWSCloudRuntimeDrift):    {driftLegDriftItemID},
				string(reducer.DomainCloudInventoryAdmission): {admissionWorkItemID},
			},
			reopenRows: map[string]int64{
				driftLegDriftItemID: 1,
				admissionWorkItemID: 1,
			},
		}
		fakeDB := &producerSettleFakeDB{tx: tx}
		store := NewIngestionStore(fakeDB)
		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation: %v", err)
		}
		if len(fakeDB.queries) != 10 {
			t.Fatalf("Phase 1 queries = %d, want 10 outside write tx", len(fakeDB.queries))
		}
		assertNoFactScansInProducerSettleTx(t, tx.queryCalls)
		if outcome != activation.ProducerCompleted {
			t.Fatalf("outcome = %q, want completed", outcome)
		}
		if counts[string(reducercontract.DomainAWSCloudRuntimeDrift)] != 1 {
			t.Fatalf("counts[aws_cloud_runtime_drift] = %d, want 1", counts[string(reducercontract.DomainAWSCloudRuntimeDrift)])
		}
		if counts[string(reducercontract.DomainCloudInventoryAdmission)] != 1 {
			t.Fatalf("counts[cloud_inventory_admission] = %d, want 1", counts[string(reducercontract.DomainCloudInventoryAdmission)])
		}
		// Only aws_cloud_runtime_drift clears aws_drift_reopen_fingerprints.
		if got := deletedFingerprintWorkItemIDs(tx.execCalls); !slices.Equal(got, []string{driftLegDriftItemID}) {
			t.Fatalf("deletedFingerprintIDs = %v, want [%s]", got, driftLegDriftItemID)
		}
	})

	t.Run("terraform_backends config activation reopens both drift and cloud_inventory_admission", func(t *testing.T) {
		t.Parallel()
		work := driftLegObligation(driftLegConfigScope, driftLegConfigGen)
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID,
			obligation:       work,
			configDependentsByDom: map[string][]string{
				string(reducer.DomainAWSCloudRuntimeDrift):    {driftLegDriftItemID},
				string(reducer.DomainCloudInventoryAdmission): {admissionWorkItemID},
			},
			reopenRows: map[string]int64{
				driftLegDriftItemID: 1,
				admissionWorkItemID: 1,
			},
		}
		fakeDB := &producerSettleFakeDB{tx: tx}
		store := NewIngestionStore(fakeDB)
		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation(config): %v", err)
		}
		if len(fakeDB.queries) != 10 {
			t.Fatalf("Phase 1 queries = %d, want 10 outside write tx", len(fakeDB.queries))
		}
		assertNoFactScansInProducerSettleTx(t, tx.queryCalls)
		if outcome != activation.ProducerCompleted {
			t.Fatalf("outcome = %q, want completed", outcome)
		}
		if counts[string(reducercontract.DomainAWSCloudRuntimeDrift)] != 1 {
			t.Fatalf("counts[aws_cloud_runtime_drift] = %d, want 1", counts[string(reducercontract.DomainAWSCloudRuntimeDrift)])
		}
		if counts[string(reducercontract.DomainCloudInventoryAdmission)] != 1 {
			t.Fatalf("counts[cloud_inventory_admission] = %d, want 1", counts[string(reducercontract.DomainCloudInventoryAdmission)])
		}
	})
}
