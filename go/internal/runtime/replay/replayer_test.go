// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package replay

import (
	"context"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectMetricMap(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("ManualReader.Collect() error = %v", err)
	}
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func TestTelemetryReplayerEnforcesCardinalityCapsPrefixAndLabelSafety(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	// Tight caps: max 2 instruments, max 2 series per metric, max 3 total series.
	drops, _ := mp.Meter("test").Int64Counter("eshu_dp_test_drops_total")
	replayer := New(mp.Meter("test"), Options{Drops: drops, MaxInstruments: 2, MaxSeriesPerMetric: 2, MaxTotalSeries: 3})

	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			// Rejected: missing eshu_dp_ prefix.
			{Name: "custom_unprefixed_total", Labels: map[string]string{"outcome": "ok"}, Value: 1},
			// Rejected: forbidden high-cardinality label key.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"scope_id": "repo-123"}, Value: 1},
			// Rejected: forbidden url label key.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"url": "https://example.invalid"}, Value: 1},
			// Admitted: instrument 1, series 1 (total 1).
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: 2},
			// Admitted: instrument 1, series 2 (total 2).
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "err"}, Value: 3},
			// Dropped: exceeds maxSeriesPerMetric (2) for eshu_dp_capped_a_total.
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "retry"}, Value: 99},
			// Admitted: instrument 2, series 1 (total 3).
			{Name: "eshu_dp_capped_b_total", Labels: map[string]string{"outcome": "ok"}, Value: 4},
			// Dropped: exceeds maxTotalSeries (3).
			{Name: "eshu_dp_capped_b_total", Labels: map[string]string{"outcome": "err"}, Value: 88},
			// Dropped: exceeds maxInstruments (2) and maxTotalSeries (3).
			{Name: "eshu_dp_capped_c_total", Labels: map[string]string{"outcome": "ok"}, Value: 77},
		},
	})

	// Re-emitting an already-admitted series after hitting the cap still accumulates.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: 5},
		},
	})

	// Invalid telemetry (negative value) must be ignored safely without panicking.
	replayer.Replay(context.Background(), &sdkcollector.Telemetry{
		Counters: []sdkcollector.CounterDelta{
			{Name: "eshu_dp_capped_a_total", Labels: map[string]string{"outcome": "ok"}, Value: -1},
		},
	})

	metrics := collectMetricMap(t, reader)
	if _, leaked := metrics["custom_unprefixed_total"]; leaked {
		t.Fatal("non-eshu_dp_* metric was replayed")
	}
	if _, leaked := metrics["eshu_dp_capped_c_total"]; leaked {
		t.Fatal("instrument past maxInstruments cap was replayed")
	}

	aData, ok := metrics["eshu_dp_capped_a_total"].Data.(metricdata.Sum[float64])
	if !ok {
		t.Fatalf("missing eshu_dp_capped_a_total: %#v", metrics)
	}
	if len(aData.DataPoints) != 2 {
		t.Fatalf("eshu_dp_capped_a_total series count = %d, want 2 (per-metric cap)", len(aData.DataPoints))
	}
	gotA := make(map[string]float64, 2)
	for _, dp := range aData.DataPoints {
		val, _ := dp.Attributes.Value(attribute.Key("outcome"))
		gotA[val.AsString()] = dp.Value
	}
	if gotA["ok"] != 7 || gotA["err"] != 3 {
		t.Fatalf("eshu_dp_capped_a_total values = %v, want {ok:7, err:3}", gotA)
	}

	bData, ok := metrics["eshu_dp_capped_b_total"].Data.(metricdata.Sum[float64])
	if !ok || len(bData.DataPoints) != 1 || bData.DataPoints[0].Value != 4 {
		t.Fatalf("eshu_dp_capped_b_total = %#v, want 1 series with value 4 (total cap)", metrics["eshu_dp_capped_b_total"])
	}
}
