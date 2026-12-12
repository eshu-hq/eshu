// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestCrossplanePackageResolutionCounterIsRegisteredAndLabeledByOutcome pins
// the eshu_dp_crossplane_package_resolution_total registration (issue #12641):
// the counter exists under its documented name and keeps one series per
// outcome, so an operator can tell unresolved packages from ambiguous ones.
func TestCrossplanePackageResolutionCounterIsRegisteredAndLabeledByOutcome(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.CrossplanePackageResolution == nil {
		t.Fatal("CrossplanePackageResolution counter was not registered")
	}

	ctx := context.Background()
	inst.CrossplanePackageResolution.Add(ctx, 3, metric.WithAttributes(AttrOutcome("linked")))
	inst.CrossplanePackageResolution.Add(ctx, 2, metric.WithAttributes(AttrOutcome("unresolved")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_crossplane_package_resolution_total"
	for outcome, want := range map[string]int64{"linked": 3, "unresolved": 2} {
		got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionOutcome: outcome})
		if got != want {
			t.Errorf("%s{outcome=%q} = %d, want %d", name, outcome, got, want)
		}
	}
}
