// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestWinnersMaintainerReportsTheScopeBudget pins the #11836 operator
// signals the maintainer owns: a committed tick's span and log line carry
// the scope expansion fields, and the dirty-log sample feeds the queued
// scope-marks gauge.
func TestWinnersMaintainerReportsTheScopeBudget(t *testing.T) {
	t.Parallel()

	inst, reader := winnersSignalsHarness(t)
	stamp := time.Now()
	var logs bytes.Buffer
	spans := tracetest.NewSpanRecorder()
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: &fakeWinnersRebuilder{result: winners.SupplyChainImpactWinnersResweep{
			Unchanged: 1, Bounded: true, Remaining: 9,
			ScopePairsExpanded: 3, ScopePairsDeferred: 9, ScopeRowsExpanded: 12,
		}},
		LeaseManager:   &fakeWinnersLeaseManager{claim: true},
		DirtyLogReader: fakeDirtyStats{stats: winners.SupplyChainImpactWinnersDirtyStats{Depth: 9, ScopeMarks: 9}},
		Now:            func() time.Time { return stamp },
		Instruments:    inst,
		Tracer:         sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test"),
		Logger:         slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d, want 1", len(ended))
	}
	attrs := map[string]int64{}
	for _, kv := range ended[0].Attributes() {
		attrs[string(kv.Key)] = kv.Value.AsInt64()
	}
	if attrs["scope_pairs_expanded"] != 3 || attrs["scope_pairs_deferred"] != 9 || attrs["scope_rows_expanded"] != 12 {
		t.Errorf("span attributes = %v, want the scope expansion fields 3/9/12", attrs)
	}
	for _, want := range []string{`"scope_pairs_expanded":3`, `"scope_pairs_deferred":9`, `"scope_rows_expanded":12`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log line %q is missing %s", logs.String(), want)
		}
	}

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var marks []float64
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if gauge, ok := metric.Data.(metricdata.Gauge[float64]); ok && metric.Name == "eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks" {
				for _, dp := range gauge.DataPoints {
					marks = append(marks, dp.Value)
				}
			}
		}
	}
	if len(marks) != 1 || marks[0] != 9 {
		t.Fatalf("dirty_log_scope_marks samples = %v, want [9]", marks)
	}
}
