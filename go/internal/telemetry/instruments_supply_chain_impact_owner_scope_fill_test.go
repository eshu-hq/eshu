// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestOwnerScopeFillInstrumentsRecordBoundedLabelsAndAreNilSafe proves the four
// owner-scope fill signals register, count under their closed label sets, ignore
// zero row counts, and are safe on a nil receiver and an unregistered Instruments.
func TestOwnerScopeFillInstrumentsRecordBoundedLabelsAndAreNilSafe(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	inst := &Instruments{}
	if err := registerSupplyChainImpactOwnerScopeFillInstruments(meter, inst); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx := context.Background()
	inst.RecordSupplyChainImpactOwnerScopeFillStep(ctx, SupplyChainImpactOwnerScopeFillStepChunk)
	inst.RecordSupplyChainImpactOwnerScopeFillRows(ctx, SupplyChainImpactOwnerScopeFillRowsFilled, 11)
	inst.RecordSupplyChainImpactOwnerScopeFillRows(ctx, SupplyChainImpactOwnerScopeFillRowsSkipped, 0)
	inst.RecordSupplyChainImpactOwnerScopeFillPause(ctx, SupplyChainImpactOwnerScopeFillPauseReplayLag)
	inst.RecordSupplyChainImpactOwnerScopeFillComplete(ctx, true)

	var nilInst *Instruments
	nilInst.RecordSupplyChainImpactOwnerScopeFillStep(ctx, SupplyChainImpactOwnerScopeFillStepChunk)
	nilInst.RecordSupplyChainImpactOwnerScopeFillRows(ctx, SupplyChainImpactOwnerScopeFillRowsFilled, 1)
	nilInst.RecordSupplyChainImpactOwnerScopeFillPause(ctx, SupplyChainImpactOwnerScopeFillPauseFreeDisk)
	nilInst.RecordSupplyChainImpactOwnerScopeFillComplete(ctx, true)
	(&Instruments{}).RecordSupplyChainImpactOwnerScopeFillStep(ctx, SupplyChainImpactOwnerScopeFillStepGap)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					label := ""
					for _, kv := range point.Attributes.ToSlice() {
						label = kv.Value.AsString()
					}
					got[m.Name+"/"+label] += point.Value
				}
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					got[m.Name] += point.Value
				}
			}
		}
	}
	for key, want := range map[string]int64{
		"eshu_dp_supply_chain_impact_owner_scope_fill_steps_total/chunk":       1,
		"eshu_dp_supply_chain_impact_owner_scope_fill_rows_total/filled":       11,
		"eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total/replay_lag": 1,
		"eshu_dp_supply_chain_impact_owner_scope_fill_complete":                1,
	} {
		if got[key] != want {
			t.Errorf("%s = %d, want %d (all: %v)", key, got[key], want, got)
		}
	}
	if _, ok := got["eshu_dp_supply_chain_impact_owner_scope_fill_rows_total/skipped"]; ok {
		t.Error("a zero skipped row count recorded a sample")
	}
}
