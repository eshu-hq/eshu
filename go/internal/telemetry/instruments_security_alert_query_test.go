// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership proves the
// empty-answer counter carries the host_scope_membership_unknown reason the
// coverage classifier emits for a host-claim satellite no decoded target
// provably covers. It reads the production outputs, not the test's own
// literals: the registered instrument description must name the reason (the
// lockstep with the closed reason set the handler publishes), and an Add
// through the registered counter with that reason must land in the export.
func TestSecurityAlertEmptyAnswersCounterRecordsUnknownMembership(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	const metricName = "eshu_dp_query_security_alert_empty_answers_total"

	ctx := context.Background()
	inst.QuerySecurityAlertEmptyAnswers.Add(ctx, 1, metric.WithAttributes(
		AttrCoverageState("not_configured"),
		AttrReason("host_scope_membership_unknown"),
	))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	description := ""
	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == metricName {
				description = m.Description
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("metric %s not exported", metricName)
	}
	// The description is the closed reason vocabulary operators read: it
	// must name the satellite-membership reason, and the assertion must
	// actually read it, so a token no production path emits is absent.
	if !strings.Contains(description, "host_scope_membership_unknown") {
		t.Fatalf("metric %s description %q does not name host_scope_membership_unknown", metricName, description)
	}
	if strings.Contains(description, "not_a_coverage_reason") {
		t.Fatalf("metric %s description %q names a token no production path emits", metricName, description)
	}
	want := map[string]string{
		MetricDimensionCoverageState: "not_configured",
		MetricDimensionReason:        "host_scope_membership_unknown",
	}
	if got := searchIndexCounterValue(t, rm, metricName, want); got != 1 {
		t.Fatalf("empty answers counter = %d, want 1", got)
	}
}
