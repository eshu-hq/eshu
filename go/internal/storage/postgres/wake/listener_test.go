// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestWorkWakeListenerSeedsZeroBaselineOnInitialConnect proves the listener
// keeps both counters absent before a successful LISTEN (including after a
// failed Run attempt) and exports 0 with the matching stage attribute once the
// first LISTEN succeeds (#11941 Defect B).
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
		DSN:            "postgres://user:pass@127.0.0.1:1/eshu?sslmode=disable",
		Stage:          StageProjector,
		Channels:       []string{ChannelProjector},
		ConnectTimeout: 50 * time.Millisecond,
		Instruments:    instruments,
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener: %v", err)
	}

	// Negative contract: counters remain absent before initial connect and
	// after a failed/canceled Run attempt that never completes LISTEN.
	failCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := listener.Run(failCtx); err != nil {
		t.Fatalf("Run on canceled unreachable DSN: %v", err)
	}

	var rmBefore metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rmBefore); err != nil {
		t.Fatalf("Collect metrics before connect: %v", err)
	}
	for _, name := range []string{
		"eshu_dp_work_wake_reconnects_total",
		"eshu_dp_work_wake_notifications_total",
	} {
		if _, present := findWorkWakeCounterForStage(rmBefore, name, StageProjector); present {
			t.Fatalf("%s present before any successful LISTEN, want absent", name)
		}
	}

	// Positive contract: initial LISTEN seeds 0 with the listener's stage label.
	listener.seedZeroBaseline(context.Background())

	var rmAfter metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rmAfter); err != nil {
		t.Fatalf("Collect metrics after initial connect: %v", err)
	}
	for _, name := range []string{
		"eshu_dp_work_wake_reconnects_total",
		"eshu_dp_work_wake_notifications_total",
	} {
		value, present := findWorkWakeCounterForStage(rmAfter, name, StageProjector)
		if !present {
			t.Fatalf("%s absent after initial connect, want exported 0 baseline with stage=%q", name, StageProjector)
		}
		if value != 0 {
			t.Fatalf("%s = %d after initial connect, want 0 baseline", name, value)
		}
	}

	// Nil-instruments safety: seedZeroBaseline must be a no-op when telemetry is unwired.
	unwired, err := NewWorkWakeListener(ListenerConfig{
		DSN:      "postgres://user:pass@127.0.0.1:1/eshu?sslmode=disable",
		Stage:    StageProjector,
		Channels: []string{ChannelProjector},
	})
	if err != nil {
		t.Fatalf("NewWorkWakeListener (nil instruments): %v", err)
	}
	unwired.seedZeroBaseline(context.Background())
}

// findWorkWakeCounterForStage totals one int64 counter for datapoints matching
// stage and reports whether a matching series was exported at all.
func findWorkWakeCounterForStage(rm metricdata.ResourceMetrics, name, stage string) (int64, bool) {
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
			for _, dp := range sum.DataPoints {
				v, ok := dp.Attributes.Value(attribute.Key("stage"))
				if !ok || v.AsString() != stage {
					continue
				}
				present = true
				total += dp.Value
			}
		}
	}
	return total, present
}
