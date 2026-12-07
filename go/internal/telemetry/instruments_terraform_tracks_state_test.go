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

func TestCanonicalTerraformTracksStateSkippedInstrumentRegistered(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })

	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.CanonicalTerraformTracksStateSkipped == nil {
		t.Fatal("CanonicalTerraformTracksStateSkipped is nil")
	}

	reasons := []string{
		"resolver_not_wired",
		"blank_backend_uid",
		"no_owner",
		"ambiguous_owner",
		"blank_backend_identity",
		"transient_failure",
		"unresolved_ownership",
	}
	for _, reason := range reasons {
		inst.CanonicalTerraformTracksStateSkipped.Add(ctx, 1, metric.WithAttributes(AttrReason(reason)))
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, reason := range reasons {
		got := int64CounterValue(t, rm, "eshu_dp_canonical_terraform_tracks_state_skipped_total", map[string]string{
			MetricDimensionReason: reason,
		})
		if got != 1 {
			t.Fatalf("counter for reason=%q = %d, want 1", reason, got)
		}
	}
}
