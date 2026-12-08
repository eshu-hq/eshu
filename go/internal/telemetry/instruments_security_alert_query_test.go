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
// empty-answer counter carries the host_scope_membership_unknown reason:
// the registered instrument description names the token operators read,
// and an Add through the registered counter with that reason lands in the
// export. No test compares the description against the classifier's closed
// reason set; the pinned-set and OpenAPI enum tests keep the classifier set
// and the published enum in lockstep.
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
	// The description is the reason vocabulary operators read: it must
	// name the satellite-membership reason.
	if !strings.Contains(description, "host_scope_membership_unknown") {
		t.Fatalf("metric %s description %q does not name host_scope_membership_unknown", metricName, description)
	}
	want := map[string]string{
		MetricDimensionCoverageState: "not_configured",
		MetricDimensionReason:        "host_scope_membership_unknown",
	}
	if got := searchIndexCounterValue(t, rm, metricName, want); got != 1 {
		t.Fatalf("empty answers counter = %d, want 1", got)
	}
}
