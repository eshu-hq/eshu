// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
)

func TestProducerSettleReopensCloudInventoryAdmissionOnStateAndConfigActivation12419(t *testing.T) {
	t.Parallel()

	// L2 canonical order: CrossScopeCorrelationReopenDomains must include
	// cloud_inventory_admission after aws_cloud_runtime_drift.
	domains := CrossScopeCorrelationReopenDomains()
	driftIdx := slices.Index(domains, string(reducer.DomainAWSCloudRuntimeDrift))
	admissionIdx := slices.Index(domains, string(reducer.DomainCloudInventoryAdmission))
	if driftIdx < 0 || admissionIdx < 0 || admissionIdx <= driftIdx {
		t.Fatalf("CrossScopeCorrelationReopenDomains() = %v, want cloud_inventory_admission after aws_cloud_runtime_drift", domains)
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
		store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation: %v", err)
		}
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
		store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation(config): %v", err)
		}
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
