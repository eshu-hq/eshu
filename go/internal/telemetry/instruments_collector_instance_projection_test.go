// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// projectionRepairPoints collects one #11715 metric as outcome -> value. A gauge
// is keyed by the empty string.
func projectionRepairPoints(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := make(map[string]int64)
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					value, _ := point.Attributes.Value(AttrOutcome("").Key)
					points[value.AsString()] += point.Value
				}
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					if point.Attributes.Len() != 0 {
						t.Fatalf("%s carries attributes %v, want none", name, point.Attributes)
					}
					points[""] = point.Value
				}
			default:
				t.Fatalf("%s data = %T, want an int64 sum or gauge", name, m.Data)
			}
		}
	}
	return points
}

// TestCollectorInstanceProjectionRepairRecordsPassRowsAndBacklog pins the
// #11715 repair signals: one pass counter by closed outcome, one row counter
// split into repaired, raced, and suppressed, and a gauge of enabled live rows
// still not current.
func TestCollectorInstanceProjectionRepairRecordsPassRowsAndBacklog(t *testing.T) {
	t.Parallel()

	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 3, 1, 2, 1, 4)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 0, 0, 0, 0, 0)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 2, 0, 0, 7, 5)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairCanceled, 1, 0, 1, 9, 6)

	passes := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_repair_passes_total")
	if passes["success"] != 2 || passes["error"] != 1 || passes["canceled"] != 1 || len(passes) != 3 {
		t.Fatalf("passes = %v, want success=2 error=1 canceled=1", passes)
	}
	rows := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_repair_rows_total")
	if rows["repaired"] != 6 || rows["raced"] != 1 || rows["suppressed"] != 3 || len(rows) != 3 {
		t.Fatalf("rows = %v, want repaired=6 raced=1 suppressed=3 and no other outcome", rows)
	}
	// The gauge holds the last successful pass's value; an error or canceled
	// pass does not overwrite it, because it did not measure the backlog.
	backlog := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_not_current_rows")
	if got, ok := backlog[""]; !ok || got != 0 {
		t.Fatalf("not current gauge = %v, want 0 from the last successful pass", backlog)
	}
	acked := projectionRepairPoints(t, reader, "eshu_dp_collector_instance_projection_acked_disabled_not_current_rows")
	if got, ok := acked[""]; !ok || got != 0 || len(acked) != 1 {
		t.Fatalf("acked disabled not current gauge = %v, want one unlabeled 0 from the last successful pass", acked)
	}
}

// TestCollectorInstanceProjectionAckedDisabledNotCurrentGauge pins the #11755
// gauge of disabled or deactivated rows the satellite acknowledgements reader
// still refuses: it follows the not-current gauge's rule, recorded on a
// successful pass only, unlabeled, holding the last measured value across
// failed and canceled passes, and absent until a pass succeeds.
func TestCollectorInstanceProjectionAckedDisabledNotCurrentGauge(t *testing.T) {
	t.Parallel()

	const name = "eshu_dp_collector_instance_projection_acked_disabled_not_current_rows"
	instruments, reader := testBaselineInstruments(t)
	ctx := context.Background()
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 0, 0, 0, 0, 8)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairCanceled, 0, 0, 0, 0, 8)
	if points := projectionRepairPoints(t, reader, name); len(points) != 0 {
		t.Fatalf("gauge = %v after only failed and canceled passes, want no measurement", points)
	}
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 2, 0, 1, 0, 3)
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairError, 0, 0, 0, 0, 9)
	if points := projectionRepairPoints(t, reader, name); len(points) != 1 || points[""] != 3 {
		t.Fatalf("gauge = %v, want the last successful pass's 3", points)
	}
	instruments.RecordCollectorInstanceProjectionRepair(ctx, CollectorInstanceProjectionRepairSuccess, 0, 0, 0, 0, -2)
	if points := projectionRepairPoints(t, reader, name); len(points) != 1 || points[""] != 0 {
		t.Fatalf("gauge = %v, want a negative count clamped to 0", points)
	}
}

func TestCollectorInstanceProjectionRepairOutcomesAreClosed(t *testing.T) {
	t.Parallel()

	want := []string{"success", "error", "canceled"}
	got := CollectorInstanceProjectionRepairOutcomes()
	if !slices.Equal(got, want) {
		t.Fatalf("CollectorInstanceProjectionRepairOutcomes() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if CollectorInstanceProjectionRepairOutcomes()[0] != "success" {
		t.Fatal("CollectorInstanceProjectionRepairOutcomes() returned the backing array")
	}
}

// TestCollectorInstanceProjectionRepairIsNilSafe: telemetry never fails a tick.
func TestCollectorInstanceProjectionRepairIsNilSafe(t *testing.T) {
	t.Parallel()

	var nilInstruments *Instruments
	nilInstruments.RecordCollectorInstanceProjectionRepair(context.Background(), CollectorInstanceProjectionRepairSuccess, 1, 1, 1, 1, 1)
	(&Instruments{}).RecordCollectorInstanceProjectionRepair(context.Background(), CollectorInstanceProjectionRepairSuccess, 1, 1, 1, 1, 1)
}
