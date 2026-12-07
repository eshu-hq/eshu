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

// TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership proves the
// empty-answer counter carries the host_scope_membership_unknown reason the
// coverage classifier emits for a host-claim satellite no decoded target
// provably covers: the emission path stays in lockstep with the closed
// reason set the handler publishes.
func TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	ctx := context.Background()
	inst.QuerySecurityAlertEmptyAnswers.Add(ctx, 1, metric.WithAttributes(
		AttrCoverageState("not_configured"),
		AttrReason("host_scope_membership_unknown"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	want := map[string]string{
		MetricDimensionCoverageState: "not_configured",
		MetricDimensionReason:        "host_scope_membership_unknown",
	}
	if got := searchIndexCounterValue(t, rm, "eshu_dp_query_security_alert_empty_answers_total", want); got != 1 {
		t.Fatalf("empty answers counter = %d, want 1", got)
	}
}
