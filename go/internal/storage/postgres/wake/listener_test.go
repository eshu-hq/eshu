// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestWorkWakeListenerSeedsZeroBaselineOnInitialConnect proves the listener
// exports 0 for eshu_dp_work_wake_{reconnects,notifications}_total as soon as
// the first LISTEN succeeds, so a healthy connected pod reports immediately
// while absent still means disabled or never-connected (#11941 Defect B,
// zero-baseline convention from metrics_gather.go:89-92).
func TestWorkWakeListenerSeedsZeroBaselineOnInitialConnect(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("work-wake-zero-baseline-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	listener, err := NewWorkWakeListener(ListenerConfig{
		DSN:         "postgres://user:pass@localhost:5432/eshu?sslmode=disable",
		Stage:       StageProjector,
		Channels:    []string{ChannelProjector},
		Instruments: instruments,
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener: %v", err)
	}

	listener.seedZeroBaseline(context.Background())

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	for _, name := range []string{
		"eshu_dp_work_wake_reconnects_total",
		"eshu_dp_work_wake_notifications_total",
	} {
		value, present := findWorkWakeCounter(rm, name)
		if !present {
			t.Fatalf("%s absent after initial connect, want exported 0 baseline", name)
		}
		if value != 0 {
			t.Fatalf("%s = %d after initial connect, want 0 baseline", name, value)
		}
	}
}

// findWorkWakeCounter totals one int64 counter and reports whether the series
// was exported at all (absent vs zero is the Defect B distinction).
func findWorkWakeCounter(rm metricdata.ResourceMetrics, name string) (int64, bool) {
	var total int64
	present := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			present = true
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total, present
}
