// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectBaselineInt64Gauge(t *testing.T, fx *baselineServiceTestFixtures, name string) (int64, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := fx.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			if ok && len(gauge.DataPoints) > 0 {
				return gauge.DataPoints[0].Value, true
			}
		}
	}
	return 0, false
}

// TestLoadNVDBaselinePlanInputsPauseAndFailClosed proves the #10829 service
// loader reads the controls row, sets Paused and eshu_dp_nvd_baseline_paused,
// and fails closed (holding planning with a WARN) when the control reader is
// nil or returns an error.
func TestLoadNVDBaselinePlanInputsPauseAndFailClosed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 14, 0, 0, 0, time.UTC)
	config := baselineTestConfig("run-pause", 2002)

	t.Run("paused row sets inputs.Paused and gauge=1", func(t *testing.T) {
		t.Parallel()
		fx := newBaselineServiceTestFixtures(now, config)
		fx.controls.found = true
		fx.controls.state = NVDBaselineControlState{Paused: true}

		inputs := fx.service.loadNVDBaselinePlanInputs(context.Background(), config, "inst-1", now)
		if !inputs.Paused {
			t.Fatal("inputs.Paused = false, want true")
		}
		if got, ok := collectBaselineInt64Gauge(t, fx, "eshu_dp_nvd_baseline_paused"); !ok || got != 1 {
			t.Fatalf("eshu_dp_nvd_baseline_paused = (%d, %v), want (1, true)", got, ok)
		}
	})

	t.Run("absent row sets inputs.Paused=false and gauge=0", func(t *testing.T) {
		t.Parallel()
		fx := newBaselineServiceTestFixtures(now, config)

		inputs := fx.service.loadNVDBaselinePlanInputs(context.Background(), config, "inst-1", now)
		if inputs.Paused {
			t.Fatal("inputs.Paused = true, want false")
		}
		if got, ok := collectBaselineInt64Gauge(t, fx, "eshu_dp_nvd_baseline_paused"); !ok || got != 0 {
			t.Fatalf("eshu_dp_nvd_baseline_paused = (%d, %v), want (0, true)", got, ok)
		}
	})

	t.Run("nil control reader fails closed", func(t *testing.T) {
		t.Parallel()
		fx := newBaselineServiceTestFixtures(now, config)
		fx.service.NVDBaselineControlReader = nil

		inputs := fx.service.loadNVDBaselinePlanInputs(context.Background(), config, "inst-1", now)
		if inputs.Trip.Outcome != "" {
			t.Fatalf("inputs.Trip.Outcome = %q, want zero (fail closed) on nil control reader", inputs.Trip.Outcome)
		}
		if !baselineWarned(*fx.messages) {
			t.Fatalf("messages = %v, want WARN on nil control reader", *fx.messages)
		}
	})

	t.Run("unreadable control store fails closed", func(t *testing.T) {
		t.Parallel()
		fx := newBaselineServiceTestFixtures(now, config)
		fx.controls.err = errors.New("db unavailable")

		inputs := fx.service.loadNVDBaselinePlanInputs(context.Background(), config, "inst-1", now)
		if inputs.Trip.Outcome != "" {
			t.Fatalf("inputs.Trip.Outcome = %q, want zero (fail closed) on control read error", inputs.Trip.Outcome)
		}
		if !baselineWarned(*fx.messages) {
			t.Fatalf("messages = %v, want WARN on control read error", *fx.messages)
		}
	})
}
