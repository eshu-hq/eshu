// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gate

import (
	"context"
	"errors"
	"testing"
	"time"

	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestGateAcquireRecordsPauseCounter(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("probe boom")
	cases := []struct {
		name  string
		state supplyevidence.StableKeyFillPauseState
		err   error
	}{
		{"index", supplyevidence.StableKeyFillPauseState{IndexBuilding: true}, nil},
		{"lag", supplyevidence.StableKeyFillPauseState{ReplayLag: time.Hour}, nil},
		{"probe", supplyevidence.StableKeyFillPauseState{}, sentinel},
	}
	for _, tc := range cases {
		g := New(Config{MaxConcurrent: 1, Instruments: inst, Probe: func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
			return tc.state, tc.err
		}})
		if _, reason, _ := g.Acquire(context.Background(), map[string]string{"index": "search_document_sweeper", "lag": "config_state_drift_catchup_sweeper", "probe": "secret_lines_repair"}[tc.name]); reason == "" {
			t.Fatalf("%s: expected pause", tc.name)
		}
	}
	// Concurrency limit.
	g := New(Config{MaxConcurrent: 1, Instruments: inst, Probe: func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
		return supplyevidence.StableKeyFillPauseState{}, nil
	}})
	rel, _, _ := g.Acquire(context.Background(), "package_manifest_backfill")
	if _, reason, _ := g.Acquire(context.Background(), "infra_inventory_reconcile"); reason != PauseReasonConcurrencyLimit {
		t.Fatalf("reason = %q", reason)
	}
	rel()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_reducer_maintenance_gate_pauses_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				loop, _ := dp.Attributes.Value(telemetry.MetricDimensionLoop)
				reason, _ := dp.Attributes.Value(telemetry.MetricDimensionReason)
				got[loop.AsString()+"/"+reason.AsString()] = dp.Value
			}
		}
	}
	want := map[string]int64{
		"search_document_sweeper/index_build": 1, "config_state_drift_catchup_sweeper/replay_lag": 1,
		"secret_lines_repair/probe_error": 1, "infra_inventory_reconcile/concurrency_limit": 1,
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
