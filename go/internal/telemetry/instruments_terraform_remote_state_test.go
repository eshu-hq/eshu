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

// TestTerraformRemoteStateResolutionCounterIsLabeledByDirectionAndOutcome
// pins eshu_dp_terraform_remote_state_resolution_total (issue #12701): one
// series per (direction, outcome), so an operator can tell reader-side
// (forward) from owner-side (reverse) resolution and linked from ambiguous.
func TestTerraformRemoteStateResolutionCounterIsLabeledByDirectionAndOutcome(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.TerraformRemoteStateResolution == nil {
		t.Fatal("TerraformRemoteStateResolution counter was not registered")
	}

	ctx := context.Background()
	inst.TerraformRemoteStateResolution.Add(ctx, 3, metric.WithAttributes(AttrDirection("forward"), AttrOutcome("linked")))
	inst.TerraformRemoteStateResolution.Add(ctx, 2, metric.WithAttributes(AttrDirection("reverse"), AttrOutcome("ambiguous")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_terraform_remote_state_resolution_total"
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionDirection: "forward", MetricDimensionOutcome: "linked"}); got != 3 {
		t.Errorf("%s{forward,linked} = %d, want 3", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionDirection: "reverse", MetricDimensionOutcome: "ambiguous"}); got != 2 {
		t.Errorf("%s{reverse,ambiguous} = %d, want 2", name, got)
	}
}

// TestRelationshipGenerationRetractionsCounterIsLabeledByKind pins
// eshu_dp_relationship_generation_retractions_total (issue #12724): one
// series per kind, so an operator can tell deleted evidence from pruned
// resolutions and reopened retract intents.
func TestRelationshipGenerationRetractionsCounterIsLabeledByKind(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.RelationshipGenerationRetractions == nil {
		t.Fatal("RelationshipGenerationRetractions counter was not registered")
	}
	ctx := context.Background()
	inst.RelationshipGenerationRetractions.Add(ctx, 4, metric.WithAttributes(AttrKind("remote_state_evidence_deleted")))
	inst.RelationshipGenerationRetractions.Add(ctx, 1, metric.WithAttributes(AttrKind("retract_reopened")))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	const name = "eshu_dp_relationship_generation_retractions_total"
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "remote_state_evidence_deleted"}); got != 4 {
		t.Errorf("%s{remote_state_evidence_deleted} = %d, want 4", name, got)
	}
	if got := searchIndexCounterValue(t, rm, name, map[string]string{MetricDimensionKind: "retract_reopened"}); got != 1 {
		t.Errorf("%s{retract_reopened} = %d, want 1", name, got)
	}
}
