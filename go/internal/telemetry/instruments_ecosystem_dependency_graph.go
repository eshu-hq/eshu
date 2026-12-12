// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Closed label values for the ecosystem dependency graph read surface. The
// scope label mirrors the route's three validated scopes and the outcome
// label is binary, so neither label can grow with caller input.
const (
	EcosystemDependencyGraphScopePlatform  = "platform"
	EcosystemDependencyGraphScopeConnected = "connected"
	EcosystemDependencyGraphScopeAll       = "all"

	EcosystemDependencyGraphOutcomeOK    = "ok"
	EcosystemDependencyGraphOutcomeError = "error"
)

// registerEcosystemDependencyGraph registers the duration histogram and error
// counter behind GET /api/v0/ecosystem/dependency-graph on inst.
func registerEcosystemDependencyGraph(meter metric.Meter, inst *Instruments) error {
	var err error
	buckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	if inst.EcosystemDependencyGraphDuration, err = meter.Float64Histogram(
		"eshu_dp_ecosystem_dependency_graph_duration_seconds",
		metric.WithDescription("Bounded ecosystem dependency graph read duration, by closed scope and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(buckets...),
	); err != nil {
		return fmt.Errorf("register EcosystemDependencyGraphDuration histogram: %w", err)
	}
	if inst.EcosystemDependencyGraphErrors, err = meter.Int64Counter(
		"eshu_dp_ecosystem_dependency_graph_errors_total",
		metric.WithDescription("Failed ecosystem dependency graph reads, by closed scope"),
		metric.WithUnit("{read}"),
	); err != nil {
		return fmt.Errorf("register EcosystemDependencyGraphErrors counter: %w", err)
	}
	return nil
}

// RecordEcosystemDependencyGraph records one dependency graph read. Unknown
// scope or outcome values fold into the connected/error defaults so a caller
// bug can never create an unbounded label value. A nil receiver or missing
// instrument records nothing.
func (inst *Instruments) RecordEcosystemDependencyGraph(
	ctx context.Context, scope, outcome string, duration time.Duration,
) {
	if inst == nil {
		return
	}
	switch scope {
	case EcosystemDependencyGraphScopePlatform,
		EcosystemDependencyGraphScopeConnected,
		EcosystemDependencyGraphScopeAll:
	default:
		scope = EcosystemDependencyGraphScopeConnected
	}
	switch outcome {
	case EcosystemDependencyGraphOutcomeOK, EcosystemDependencyGraphOutcomeError:
	default:
		outcome = EcosystemDependencyGraphOutcomeError
	}
	attrs := metric.WithAttributes(
		attribute.String("scope", scope),
		attribute.String("outcome", outcome),
	)
	if inst.EcosystemDependencyGraphDuration != nil {
		inst.EcosystemDependencyGraphDuration.Record(ctx, duration.Seconds(), attrs)
	}
	if outcome == EcosystemDependencyGraphOutcomeError && inst.EcosystemDependencyGraphErrors != nil {
		inst.EcosystemDependencyGraphErrors.Add(ctx, 1, metric.WithAttributes(
			attribute.String("scope", scope),
		))
	}
}
