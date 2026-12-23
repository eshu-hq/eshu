// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewInstrumentsRegistersRepositoryRetirementRunnerCounters(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	if inst.RepositoryRetirementRunnerClaims == nil || inst.RepositoryRetirementRunnerHeartbeats == nil ||
		inst.RepositoryRetirementRunnerStages == nil {
		t.Fatal("repository retirement runner counters were not registered")
	}
	ctx := context.Background()
	inst.RepositoryRetirementRunnerClaims.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "claimed")))
	inst.RepositoryRetirementRunnerHeartbeats.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "renewed")))
	inst.RepositoryRetirementRunnerStages.Add(ctx, 1, metric.WithAttributes(
		attribute.String("stage", "quiesce"), attribute.String("outcome", "advanced")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"eshu_dp_repository_retirement_runner_claims_total",
		"eshu_dp_repository_retirement_runner_heartbeats_total",
		"eshu_dp_repository_retirement_runner_stages_total",
	} {
		if !seen[name] {
			t.Fatalf("metric %q not collected; saw %v", name, seen)
		}
	}
}
