// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"slices"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestDeferredBackfillBlockContract pins the closed block value set the
// eshu_dp_deferred_backfill_block_duration_seconds label may carry (#8082), the
// single block dimension key, and that NewInstruments registers the histogram.
func TestDeferredBackfillBlockContract(t *testing.T) {
	t.Parallel()

	got := []string{
		DeferredBackfillBlockCatalogLoad,
		DeferredBackfillBlockParamsBuild,
		DeferredBackfillBlockPartitionList,
		DeferredBackfillBlockMemoGate,
		DeferredBackfillBlockFactLoad,
		DeferredBackfillBlockDiscover,
		DeferredBackfillBlockWriteBatches,
		DeferredBackfillBlockFanIn,
		DeferredBackfillBlockReopen,
	}
	want := []string{
		"catalog_load", "params_build", "partition_list", "memo_gate",
		"fact_load", "discover", "write_batches", "fanin", "reopen",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("deferred backfill block values = %v, want the closed set %v", got, want)
	}
	logNames := []string{
		DeferredBackfillBlockLogCompleted,
		DeferredBackfillBlockLogFailed,
		DeferredBackfillBlockLogDegraded,
	}
	wantLogNames := []string{
		"deferred_backfill_block_completed",
		"deferred_backfill_block_failed",
		"deferred_backfill_block_degraded",
	}
	if !slices.Equal(logNames, wantLogNames) {
		t.Fatalf("deferred backfill block log line names = %v, want the closed set %v", logNames, wantLogNames)
	}
	if MetricDimensionBlock != "block" {
		t.Fatalf("MetricDimensionBlock = %q, want %q", MetricDimensionBlock, "block")
	}
	if !slices.Contains(MetricDimensionKeys(), MetricDimensionBlock) {
		t.Fatalf("MetricDimensionKeys() missing %q", MetricDimensionBlock)
	}

	provider := sdkmetric.NewMeterProvider()
	instruments, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.DeferredBackfillBlockDuration == nil {
		t.Fatal("DeferredBackfillBlockDuration histogram not registered")
	}
}

// TestDeferredBackfillTargetedInboundDescriptions pins that the targeted
// inbound rows and bytes counters register and document the per-partition
// inbound byte budget contract (#12941).
func TestDeferredBackfillTargetedInboundDescriptions(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-targeted-inbound"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	instruments.DeferredBackfillTargetedInboundRows.Add(context.Background(), 1)
	instruments.DeferredBackfillTargetedInboundBytes.Add(context.Background(), 64)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	descs := make(map[string]string, 2)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			descs[m.Name] = m.Description
		}
	}
	for _, name := range []string{
		"eshu_dp_deferred_backfill_targeted_inbound_rows_total",
		"eshu_dp_deferred_backfill_targeted_inbound_bytes_total",
	} {
		desc, ok := descs[name]
		if !ok {
			t.Fatalf("metric %s missing from collected output", name)
		}
		if !strings.Contains(desc, "each partition") {
			t.Fatalf("metric %s description = %q, want per-partition budget contract", name, desc)
		}
	}
}

// TestDeferredBackfillPartitionsParkedContract pins that NewInstruments
// registers eshu_dp_deferred_backfill_partitions_parked_total, that
// eshu_dp_deferred_backfill_targeted_duration_seconds and
// eshu_dp_activation_obligation_failures_total document
// fact_load_budget_exceeded, and that
// eshu_dp_deferred_backfill_targeted_outcomes_total does not claim it
// (targeted_outcomes_total counts owed partitions only; #11536).
func TestDeferredBackfillPartitionsParkedContract(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-deferred-park"),
	)
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if instruments.DeferredBackfillPartitionsParked == nil {
		t.Fatal("DeferredBackfillPartitionsParked counter not registered")
	}
	instruments.DeferredBackfillPartitionsParked.Add(context.Background(), 1)
	instruments.DeferredBackfillTargetedDuration.Record(context.Background(), 0.1)
	instruments.DeferredBackfillTargetedOutcomes.Add(context.Background(), 1)
	instruments.ActivationObligationFailures.Add(context.Background(), 1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	descs := make(map[string]string, 4)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			descs[m.Name] = m.Description
		}
	}
	for _, want := range []struct {
		name, substr string
	}{
		{"eshu_dp_deferred_backfill_partitions_parked_total", "fact_load_budget_exceeded"},
		{"eshu_dp_deferred_backfill_targeted_duration_seconds", "fact_load_budget_exceeded"},
		{"eshu_dp_activation_obligation_failures_total", "fact_load_budget_exceeded"},
	} {
		desc, ok := descs[want.name]
		if !ok {
			t.Fatalf("metric %s missing from collected output", want.name)
		}
		if !strings.Contains(desc, want.substr) {
			t.Fatalf("metric %s description = %q, want %q", want.name, desc, want.substr)
		}
	}
	outcomesDesc, ok := descs["eshu_dp_deferred_backfill_targeted_outcomes_total"]
	if !ok {
		t.Fatal("metric eshu_dp_deferred_backfill_targeted_outcomes_total missing from collected output")
	}
	if strings.Contains(outcomesDesc, "fact_load_budget_exceeded") {
		t.Fatalf("metric eshu_dp_deferred_backfill_targeted_outcomes_total description = %q, must not claim pass-level fact_load_budget_exceeded", outcomesDesc)
	}
}
