// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRelationshipMaintenanceInstruments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindObligation, RelationshipMaintenanceOutcomeSuccess, time.Second)
	nilInst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMissingPhase, 1)
	nilInst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeSuccess, time.Second)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindObligation, RelationshipMaintenanceOutcomeSuccess, 25*time.Millisecond)
	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindProducerActivation, RelationshipMaintenanceOutcomeSuccess, 40*time.Millisecond)
	inst.RecordRelationshipIncrementalTrigger(ctx, RelationshipIncrementalTriggerKindCompletionWake, RelationshipMaintenanceOutcomeSuccess, 10*time.Millisecond)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMissingPhase, 2)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonMemoStale, 1)
	inst.RecordRelationshipBackstopDrift(ctx, RelationshipBackstopDriftReasonArgoCDStale, 0)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeSuccess, 100*time.Millisecond)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeContended, 5*time.Millisecond)
	inst.RecordRelationshipBackstopShard(ctx, RelationshipMaintenanceOutcomeLeaseLost, 15*time.Millisecond)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	if got := int64CounterValue(t, rm, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		MetricDimensionReason: RelationshipBackstopDriftReasonMissingPhase,
	}); got != 2 {
		t.Fatalf("drift missing_phase = %d, want 2", got)
	}
	if got := int64CounterValue(t, rm, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		MetricDimensionReason: RelationshipBackstopDriftReasonMemoStale,
	}); got != 1 {
		t.Fatalf("drift memo_stale = %d, want 1", got)
	}

	triggerPoints := 0
	shardPoints := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case "eshu_dp_relationship_incremental_trigger_duration_seconds":
				for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					if v, ok := dp.Attributes.Value(attribute.Key(MetricDimensionTriggerKind)); ok && v.AsString() != "" {
						triggerPoints++
					}
				}
			case "eshu_dp_relationship_backstop_shard_duration_seconds":
				shardPoints += len(m.Data.(metricdata.Histogram[float64]).DataPoints)
			}
		}
	}
	if triggerPoints != 3 {
		t.Fatalf("trigger histogram datapoint count = %d, want 3", triggerPoints)
	}
	if shardPoints != 3 {
		t.Fatalf("shard histogram datapoint count = %d, want 3", shardPoints)
	}
}
