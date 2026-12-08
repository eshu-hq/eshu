// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestInstalledReporterIncrementsViolationsCounterEndToEnd proves the full
// production path: with telemetry.InvariantReporter installed via
// SetViolationReporter (the one line every runtime main wires), a failed
// Always assertion increments
// eshu_dp_runtime_invariant_violations_total{invariant} on the instruments it
// was built from. This covers the wiring the constructor-only
// TestInvariantReporter_ForwardsName in go/internal/telemetry cannot see:
// the installed global reporter actually firing through violated().
func TestInstalledReporterIncrementsViolationsCounterEndToEnd(t *testing.T) {
	if invariantBuildTag {
		t.Skip("prod path unreachable under -tags=invariants: violations always panic")
	}
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		_ = provider.Shutdown(context.Background())
	}()
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	SetViolationReporter(telemetry.InvariantReporter(inst))
	defer SetViolationReporter(nil)
	prodPathForTest.Store(true)
	defer prodPathForTest.Store(false)

	Always(false, Name("invariant.test_e2e_wiring"))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var got int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_runtime_invariant_violations_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("invariant violations data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range sum.DataPoints {
				name, ok := point.Attributes.Value(telemetry.MetricDimensionInvariant)
				if !ok {
					t.Fatalf("invariant violation point has no %q attribute", telemetry.MetricDimensionInvariant)
				}
				if name.AsString() == "invariant.test_e2e_wiring" {
					got += point.Value
				}
			}
		}
	}
	if got != 1 {
		t.Fatalf("eshu_dp_runtime_invariant_violations_total{invariant=%q} = %d, want 1", "invariant.test_e2e_wiring", got)
	}
}
