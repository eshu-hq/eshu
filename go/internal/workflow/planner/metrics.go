// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package derivedplanner

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Closed metric outcomes for the derived-target planner engine.
const (
	OutcomeOK    = "ok"
	OutcomeError = "error"
	OutcomeSkip  = "skipped"
)

var derivedPlannerTickDurationBuckets = []float64{
	0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120,
}

// Metrics holds the OTel/Prometheus instruments emitted by Service. All record
// methods are nil-safe so unit tests can construct Service without a meter.
type Metrics struct {
	ticks            metric.Int64Counter
	tickDuration     metric.Float64Histogram
	familyRuns       metric.Int64Counter
	workItemsAdmit   metric.Int64Counter
	openGuardDropped metric.Int64Counter
}

// NewMetrics registers the derived-target planner engine metrics on meter.
func NewMetrics(meter metric.Meter) (*Metrics, error) {
	if meter == nil {
		return nil, fmt.Errorf("derived planner metrics meter is required")
	}
	m := &Metrics{}
	var err error
	m.ticks, err = meter.Int64Counter(
		"eshu_dp_derived_planner_ticks_total",
		metric.WithDescription("Total derived-target planner reconcile ticks by closed outcome (ok, error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register derived planner ticks counter: %w", err)
	}
	m.tickDuration, err = meter.Float64Histogram(
		"eshu_dp_derived_planner_tick_duration_seconds",
		metric.WithDescription("Wall duration of one derived-target planner reconcile tick in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(derivedPlannerTickDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register derived planner tick duration histogram: %w", err)
	}
	m.familyRuns, err = meter.Int64Counter(
		"eshu_dp_derived_planner_family_runs_total",
		metric.WithDescription("Total per-family planning passes by collector_kind and closed outcome (ok, error, skipped)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register derived planner family runs counter: %w", err)
	}
	m.workItemsAdmit, err = meter.Int64Counter(
		"eshu_dp_derived_planner_work_items_admitted_total",
		metric.WithDescription("Total derived-target work items newly inserted through workflow.v1 by collector_kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register derived planner admitted work items counter: %w", err)
	}
	m.openGuardDropped, err = meter.Int64Counter(
		"eshu_dp_derived_planner_open_guard_dropped_total",
		metric.WithDescription("Total planned work items dropped by the workflow.v1 open-run scope guard by collector_kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register derived planner open-guard dropped counter: %w", err)
	}
	return m, nil
}

func (m *Metrics) recordTick(ctx context.Context, outcome string, elapsed time.Duration) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(telemetry.AttrOutcome(outcome))
	if m.ticks != nil {
		m.ticks.Add(ctx, 1, attrs)
	}
	if m.tickDuration != nil {
		m.tickDuration.Record(ctx, elapsed.Seconds(), attrs)
	}
}

func (m *Metrics) recordFamilyRun(ctx context.Context, kind scope.CollectorKind, outcome string) {
	if m == nil || m.familyRuns == nil {
		return
	}
	m.familyRuns.Add(ctx, 1, metric.WithAttributes(
		attribute.String("collector_kind", string(kind)),
		telemetry.AttrOutcome(outcome),
	))
}

func (m *Metrics) recordWorkItemsAdmitted(ctx context.Context, kind scope.CollectorKind, count int) {
	if m == nil || m.workItemsAdmit == nil || count <= 0 {
		return
	}
	m.workItemsAdmit.Add(ctx, int64(count), metric.WithAttributes(
		attribute.String("collector_kind", string(kind)),
	))
}

func (m *Metrics) recordOpenGuardDropped(ctx context.Context, kind scope.CollectorKind, count int) {
	if m == nil || m.openGuardDropped == nil || count <= 0 {
		return
	}
	m.openGuardDropped.Add(ctx, int64(count), metric.WithAttributes(
		attribute.String("collector_kind", string(kind)),
	))
}
