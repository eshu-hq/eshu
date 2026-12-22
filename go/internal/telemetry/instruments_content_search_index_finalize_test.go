// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

func TestContentSearchIndexFinalizeInstrumentsRecordClosedOutcomes(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ctx := context.Background()
	for _, outcome := range []string{
		ContentSearchIndexFinalizeOutcomeSuccess,
		ContentSearchIndexFinalizeOutcomeSkipped,
		ContentSearchIndexFinalizeOutcomeError,
		ContentSearchIndexFinalizeOutcomeCanceled,
		"not_an_outcome",
	} {
		inst.RecordContentSearchIndexFinalizeRun(ctx, outcome)
		inst.RecordContentSearchIndexFinalizeDuration(ctx, outcome, 1.5)
	}
	inst.RecordContentSearchIndexFinalizeLastSuccess(ctx, 1_700_000_000)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	runs := map[string]int64{}
	var durationPoints, gaugeValue int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_content_search_index_finalize_runs_total":
				for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
					value, _ := point.Attributes.Value(MetricDimensionOutcome)
					runs[value.AsString()] += point.Value
				}
			case "eshu_dp_content_search_index_finalize_duration_seconds":
				for _, point := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					durationPoints += int64(point.Count)
				}
			case "eshu_dp_content_search_index_finalize_last_success_unixtime":
				gaugeValue = m.Data.(metricdata.Gauge[int64]).DataPoints[0].Value
			}
		}
	}
	if len(runs) != 4 || runs["not_an_outcome"] != 0 {
		t.Fatalf("runs = %v, want exactly the four closed outcomes", runs)
	}
	if durationPoints != 4 {
		t.Fatalf("duration observations = %d, want 4 (unknown outcome dropped)", durationPoints)
	}
	if gaugeValue != 1_700_000_000 {
		t.Fatalf("last success gauge = %d, want 1700000000", gaugeValue)
	}
}

func TestContentSearchIndexFinalizeRecordersAreNilSafe(t *testing.T) {
	t.Parallel()

	var inst *Instruments
	ctx := context.Background()
	inst.RecordContentSearchIndexFinalizeRun(ctx, ContentSearchIndexFinalizeOutcomeSuccess)
	inst.RecordContentSearchIndexFinalizeDuration(ctx, ContentSearchIndexFinalizeOutcomeSuccess, 1)
	inst.RecordContentSearchIndexFinalizeLastSuccess(ctx, 1)
	(&Instruments{}).RecordContentSearchIndexFinalizeRun(ctx, ContentSearchIndexFinalizeOutcomeSuccess)
}

func TestContentSearchIndexFinalizeSpanAndGateLoopAreRegistered(t *testing.T) {
	t.Parallel()

	if !slices.Contains(SpanNames(), contract.SpanContentSearchIndexFinalize) {
		t.Fatalf("SpanNames() lacks %q", contract.SpanContentSearchIndexFinalize)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	inst.RecordMaintenanceGatePause(context.Background(), "content_search_index_finalize", MaintenanceGatePauseIndexBuild)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_reducer_maintenance_gate_pauses_total" {
				return
			}
		}
	}
	t.Fatal("maintenance gate pause for loop content_search_index_finalize was dropped")
}
