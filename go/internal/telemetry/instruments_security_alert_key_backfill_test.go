// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSecurityAlertKeyBackfillInstruments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// Nil-safe guard.
	var nilInst *Instruments
	nilInst.RecordSecurityAlertKeyBackfillPass(ctx, SecurityAlertKeyBackfillOutcomeReady, time.Second, true, true, 0, true)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	inst.RecordSecurityAlertKeyBackfillPass(ctx, SecurityAlertKeyBackfillOutcomeContended, 10*time.Millisecond, false, false, 0, false)
	inst.RecordSecurityAlertKeyBackfillPass(ctx, SecurityAlertKeyBackfillOutcomeFailed, 20*time.Millisecond, false, false, 0, false)
	inst.RecordSecurityAlertKeyBackfillPass(ctx, SecurityAlertKeyBackfillOutcomeIncomplete, 50*time.Millisecond, true, false, 4, true)
	inst.RecordSecurityAlertKeyBackfillPass(ctx, SecurityAlertKeyBackfillOutcomeReady, 30*time.Millisecond, true, true, 0, true)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	passCounts := map[string]int64{}
	var durationCount uint64
	var readyVal, orphansVal, lastSuccessVal int64
	var sawReady, sawOrphans, sawLastSuccess bool

	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_security_alert_key_backfill_passes_total":
				sum := m.Data.(metricdata.Sum[int64])
				for _, dp := range sum.DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == MetricDimensionOutcome {
							passCounts[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_security_alert_key_backfill_duration_seconds":
				hist := m.Data.(metricdata.Histogram[float64])
				for _, dp := range hist.DataPoints {
					durationCount += dp.Count
				}
			case "eshu_dp_security_alert_key_backfill_ready":
				gauge := m.Data.(metricdata.Gauge[int64])
				if len(gauge.DataPoints) == 1 {
					sawReady = true
					readyVal = gauge.DataPoints[0].Value
				}
			case "eshu_dp_security_alert_key_backfill_orphans":
				gauge := m.Data.(metricdata.Gauge[int64])
				if len(gauge.DataPoints) == 1 {
					sawOrphans = true
					orphansVal = gauge.DataPoints[0].Value
				}
			case "eshu_dp_security_alert_key_backfill_last_success_unixtime":
				gauge := m.Data.(metricdata.Gauge[int64])
				if len(gauge.DataPoints) == 1 {
					sawLastSuccess = true
					lastSuccessVal = gauge.DataPoints[0].Value
				}
			}
		}
	}

	for _, outcome := range []string{
		SecurityAlertKeyBackfillOutcomeContended,
		SecurityAlertKeyBackfillOutcomeFailed,
		SecurityAlertKeyBackfillOutcomeIncomplete,
		SecurityAlertKeyBackfillOutcomeReady,
	} {
		if passCounts[outcome] != 1 {
			t.Errorf("passes[%s] = %d, want 1", outcome, passCounts[outcome])
		}
	}
	if durationCount != 4 {
		t.Errorf("duration count = %d, want 4", durationCount)
	}
	if !sawReady || readyVal != 1 {
		t.Errorf("ready gauge = (%v, %d), want (true, 1)", sawReady, readyVal)
	}
	if !sawOrphans || orphansVal != 0 {
		t.Errorf("orphans gauge = (%v, %d), want (true, 0)", sawOrphans, orphansVal)
	}
	if !sawLastSuccess || lastSuccessVal <= 0 {
		t.Errorf("last_success gauge = (%v, %d), want (true, >0)", sawLastSuccess, lastSuccessVal)
	}
}
