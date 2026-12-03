// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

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
	inst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 42)

	// Nil receiver must be a safe no-op.
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx, SupplyChainImpactAssetDirtyTriggerOutcomeInserted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx, SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted, 1)
	nilInst.RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx, 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	found := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			found[m.Name] = true
		}
	}
	for _, want := range []string{
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
	} {
		if !found[want] {
			t.Errorf("metric %q not collected; got %v", want, found)
		}
	}
}
