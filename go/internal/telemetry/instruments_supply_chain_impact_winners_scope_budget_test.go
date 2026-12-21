// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestSupplyChainImpactWinnersScopeBudgetSignals pins the #11836 and #11964
// signals: NewInstruments registers them, pairs count by the closed outcome
// set, per-shard deferrals carry no attributes, zero or negative counts record
// nothing, the gauge reports the last sample, and a nil receiver is safe.
func TestSupplyChainImpactWinnersScopeBudgetSignals(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 2, 1, 9, 12)
	inst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 0, 0, 0, 0)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 4)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 0)
	inst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, -3)
	inst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(30)
	inst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(21)
	inst.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWinnersScopeExpansion(ctx, 1, 1, 1, 1)
	nilInst.RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx, 5)
	nilInst.RecordSupplyChainImpactWinnersDirtyLogScopeMarks(1)
	nilInst.RecordSupplyChainImpactWinnersFullSweepPrefold(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	pairs := map[string]int64{}
	var rows, prefolds, shardDeferred int64
	var shardDeferredAttrs int
	var marks []float64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "eshu_dp_supply_chain_impact_winners_scope_pairs_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					outcome, _ := dp.Attributes.Value(attribute.Key(MetricDimensionOutcome))
					pairs[outcome.AsString()] += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					shardDeferred += dp.Value
					shardDeferredAttrs += dp.Attributes.Len()
				}
			case "eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					rows += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					prefolds += dp.Value
				}
			case "eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks":
				for _, dp := range m.Data.(metricdata.Gauge[float64]).DataPoints {
					marks = append(marks, dp.Value)
				}
			}
		}
	}
	if len(pairs) != 3 || pairs[SupplyChainImpactWinnersScopePairExpanded] != 2 ||
		pairs[SupplyChainImpactWinnersScopePairEmpty] != 1 || pairs[SupplyChainImpactWinnersScopePairDeferred] != 9 {
		t.Errorf("scope pairs by outcome = %v, want expanded 2, empty 1, deferred 9", pairs)
	}
	if shardDeferred != 4 || shardDeferredAttrs != 0 {
		t.Errorf("shard scope pairs deferred = %d (attrs=%d), want 4 (attrs=0)", shardDeferred, shardDeferredAttrs)
	}
	if rows != 12 {
		t.Errorf("scope rows expanded = %d, want 12", rows)
	}
	if prefolds != 1 {
		t.Errorf("prefold steps = %d, want 1", prefolds)
	}
	if len(marks) != 1 || marks[0] != 21 {
		t.Errorf("scope marks gauge = %v, want the last sample [21]", marks)
	}
}

// TestSupplyChainImpactWinnersScannedVolumeEscapeSignal pins the #11442
// scanned-volume escape counter: NewInstruments registers it, recording adds
// one with zero attributes (the hot identifier never becomes a label), and a
// nil receiver is safe.
func TestSupplyChainImpactWinnersScannedVolumeEscapeSignal(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SupplyChainImpactWinnersScannedVolumeEscapes == nil {
		t.Fatal("NewInstruments() left SupplyChainImpactWinnersScannedVolumeEscapes nil")
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx)
	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var escapes int64
	var attrs, points int
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				points++
				escapes += dp.Value
				attrs += dp.Attributes.Len()
			}
		}
	}
	if points != 1 || escapes != 1 || attrs != 0 {
		t.Fatalf("scanned_volume_escapes_total = (points=%d, value=%d, attrs=%d), want (1, 1, 0)", points, escapes, attrs)
	}
}
