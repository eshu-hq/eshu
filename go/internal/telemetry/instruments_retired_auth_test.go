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

// The auth bootstrap/secret-seal counters and the API shutdown
// histogram retired with the core-api auth lifecycle (Wave 2 seam 1):
// the eshu-api satellite owns its own copies now, so core must not
// register series it never emits. A retained neighbour counter proves
// the collection itself is live.
func TestNewInstrumentsOmitsRetiredAuthSeries(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	if instruments.WorkflowClaimPlaneRequests == nil {
		t.Fatal("retained claim-plane counter was not registered")
	}
	ctx := context.Background()
	instruments.WorkflowClaimPlaneRequests.Add(ctx, 1, metric.WithAttributes(AttrOperation("HeartbeatClaim"), AttrOutcome("ok")))

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	seen := map[string]bool{}
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			seen[m.Name] = true
		}
	}
	if !seen["eshu_dp_workflow_claim_plane_requests_total"] {
		t.Fatalf("retained metric not emitted; saw %v", seen)
	}
	for _, retired := range []string{
		"eshu_dp_auth_secret_seal_total",
		"eshu_dp_auth_bootstrap_credential_generated_total",
		"eshu_dp_auth_bootstrap_seed_total",
		"eshu_dp_shutdown_duration_seconds",
	} {
		if seen[retired] {
			t.Fatalf("retired metric %q must not be registered by core", retired)
		}
	}
}
