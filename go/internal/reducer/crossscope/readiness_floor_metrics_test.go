// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossscope

import (
	"context"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// The floor's deferrals and settles must reach the shared
// eshu_dp_reducer_readiness_waits_total counter. Before this, the two
// cross-scope consumers (ci_cd_run_correlation and supply_chain_impact) only
// logged them, so a dashboard could not tell a consumer waiting on a stuck
// producer from one that is simply idle.
func TestApplyProducerReadinessPostLoadRecordsReadinessWaitOutcomes(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	const scope = "scope:ledger-metrics"
	consumer := reducercontract.DomainSupplyChainImpact
	ledger := newSupersessionLedger()
	readiness := &fixedProducerReadiness{ready: false}
	run := func(generation string, cycleStart, now time.Time) error {
		t.Helper()
		intent := ledgerIntent(consumer, scope, generation, cycleStart)
		signal, err := CheckProducerReadinessBeforeLoadWithLedger(context.Background(), ledger, readiness, intent, now, true)
		if err != nil {
			t.Fatalf("CheckProducerReadinessBeforeLoadWithLedger: %v", err)
		}
		return ApplyProducerReadinessPostLoad(context.Background(), nil, instruments, ledger, signal, nil, intent, now)
	}

	first := testCrossScopeNow
	if err := run("gen-n", first, first); err == nil {
		t.Fatal("gen N: want a readiness deferral")
	}
	if err := run("gen-n-plus-1", first.Add(25*time.Minute), first.Add(35*time.Minute)); err != nil {
		t.Fatalf("gen N+1: err = %v, want settle past the bound", err)
	}
	if err := run("gen-n-plus-2", first.Add(30*time.Minute), first.Add(45*time.Minute)); err != nil {
		t.Fatalf("gen N+2: err = %v, want the settled set to proceed", err)
	}

	for outcome, want := range map[string]int64{
		ReadinessWaitDeferred:       1,
		ReadinessWaitAbandoned:      1,
		ReadinessWaitSettledMissing: 1,
	} {
		if got := readinessWaitCount(t, reader, string(consumer), outcome); got != want {
			t.Fatalf("readiness_waits{domain=%s,outcome=%s} = %d, want %d", consumer, outcome, got, want)
		}
	}
}

// A ready producer commits with no wait, and records nothing.
func TestApplyProducerReadinessPostLoadRecordsNothingWhenReady(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ledger := newSupersessionLedger()
	intent := ledgerIntent(reducercontract.DomainCICDRunCorrelation, "scope:ready", "gen-1", testCrossScopeNow)
	signal, err := CheckProducerReadinessBeforeLoadWithLedger(context.Background(), ledger, &fixedProducerReadiness{ready: true}, intent, testCrossScopeNow, true)
	if err != nil {
		t.Fatalf("CheckProducerReadinessBeforeLoadWithLedger: %v", err)
	}
	if err := ApplyProducerReadinessPostLoad(context.Background(), nil, instruments, ledger, signal, nil, intent, testCrossScopeNow); err != nil {
		t.Fatalf("ApplyProducerReadinessPostLoad: %v", err)
	}
	for _, outcome := range []string{ReadinessWaitDeferred, ReadinessWaitAbandoned, ReadinessWaitSettledMissing} {
		if got := readinessWaitCount(t, reader, string(reducercontract.DomainCICDRunCorrelation), outcome); got != 0 {
			t.Fatalf("outcome %s = %d, want 0 for a ready producer", outcome, got)
		}
	}
}

func readinessWaitCount(t *testing.T, reader *sdkmetric.ManualReader, domain, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "eshu_dp_reducer_readiness_waits_total" || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				gotDomain, _ := point.Attributes.Value("domain")
				gotOutcome, _ := point.Attributes.Value("outcome")
				if gotDomain.AsString() == domain && gotOutcome.AsString() == outcome {
					total += point.Value
				}
			}
		}
	}
	return total
}
