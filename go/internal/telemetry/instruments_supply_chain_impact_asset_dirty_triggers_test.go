// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSupplyChainImpactAssetDirtyTriggerInstruments(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")

	inst, err := NewInstruments(meter)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ctx := context.Background()
	inst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeInserted, 2)
	inst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced, 5)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued, 3)
	inst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost, 2)
	inst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 42)
	inst.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, 15*time.Millisecond)
	inst.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, SupplyChainImpactCatalogIndexTargetAssetKeys, SupplyChainImpactCatalogIndexSyncOutcomeWritten, 12)
	inst.RecordSupplyChainImpactAssetInvalidationTargets(ctx, SupplyChainImpactAssetInvalidationSourcePackageIndex, 4)
	inst.RecordSupplyChainImpactEvaluationMode(ctx, SupplyChainImpactEvalModeAssetOwned)
	inst.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, true)

	// Nil receiver must be a safe no-op.
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeInserted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 1)
	nilInst.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, time.Second)
	nilInst.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, SupplyChainImpactCatalogIndexTargetVulnCatalog, SupplyChainImpactCatalogIndexSyncOutcomeWritten, 1)
	nilInst.RecordSupplyChainImpactAssetInvalidationTargets(ctx, SupplyChainImpactAssetInvalidationSourceTotal, 1)
	nilInst.RecordSupplyChainImpactEvaluationMode(ctx, SupplyChainImpactEvalModeLegacy)
	nilInst.RecordSupplyChainImpactAssetIndexBackfillComplete(ctx, false)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	found := map[string]bool{}
	completedOutcomes := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			found[m.Name] = true
			if m.Name == "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total" {
				if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
					for _, dp := range sum.DataPoints {
						if v, ok := dp.Attributes.Value("outcome"); ok {
							completedOutcomes[v.AsString()] = dp.Value
						}
					}
				}
			}
		}
	}
	for _, want := range []string{
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
		"eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds",
		"eshu_dp_supply_chain_impact_catalog_index_sync_rows_total",
		"eshu_dp_supply_chain_impact_asset_invalidation_targets_total",
		"eshu_dp_supply_chain_impact_evaluation_mode_total",
		"eshu_dp_supply_chain_impact_asset_index_backfill_complete",
	} {
		if !found[want] {
			t.Errorf("metric %q not collected; got %v", want, found)
		}
	}
	for outcome, want := range map[string]int64{
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted: 1,
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued:  3,
		SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost: 2,
	} {
		if completedOutcomes[outcome] != want {
			t.Errorf("completed_total{outcome=%q} = %d, want %d", outcome, completedOutcomes[outcome], want)
		}
	}
}
