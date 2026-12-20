// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRecordAdminReplayLedgerOutcomeClosedOutcomes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationReplay, AdminReplayLedgerOutcomeClaimed)
	(&Instruments{}).RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationReplay, AdminReplayLedgerOutcomeClaimed)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	outcomes := []string{
		AdminReplayLedgerOutcomeClaimed,
		AdminReplayLedgerOutcomeExpiredReclaimed,
		AdminReplayLedgerOutcomeDuplicate,
		AdminReplayLedgerOutcomeInProgress,
		AdminReplayLedgerOutcomeKeyReuse,
	}
	for _, outcome := range outcomes {
		inst.RecordAdminReplayLedgerOutcome(ctx, AdminReplayLedgerOperationBackfill, outcome)
	}
	nilInst.RecordAdminReplayLedgerStrandedInProgress(ctx, 2)
	(&Instruments{}).RecordAdminReplayLedgerStrandedInProgress(ctx, 2)
	inst.RecordAdminReplayLedgerStrandedInProgress(ctx, 4)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, outcome := range outcomes {
		got := int64CounterValue(t, rm, "eshu_dp_admin_replay_ledger_outcomes_total", map[string]string{
			MetricDimensionOperation: AdminReplayLedgerOperationBackfill,
			MetricDimensionOutcome:   outcome,
		})
		if got != 1 {
			t.Fatalf("counter for outcome=%q = %d, want 1", outcome, got)
		}
	}
	var gaugeFound bool
	var gaugeVal int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_admin_replay_ledger_stranded_in_progress" {
				if g, ok := m.Data.(metricdata.Gauge[int64]); ok && len(g.DataPoints) > 0 {
					gaugeFound = true
					gaugeVal = g.DataPoints[0].Value
				}
			}
		}
	}
	if !gaugeFound || gaugeVal != 4 {
		t.Fatalf("stranded gauge found=%v value=%d, want true and 4", gaugeFound, gaugeVal)
	}
}
