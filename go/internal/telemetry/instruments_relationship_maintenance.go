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

// MetricDimensionTriggerKind labels incremental relationship maintenance trigger
// duration histograms with the closed trigger_kind enum.
const MetricDimensionTriggerKind = "trigger_kind"

// Closed label values for Option 2A relationship maintenance telemetry (#11942 Stage 2B).
const (
	RelationshipIncrementalTriggerKindObligation         = "obligation"
	RelationshipIncrementalTriggerKindProducerActivation = "producer_activation"
	RelationshipIncrementalTriggerKindCompletionWake     = "completion_wake"
	RelationshipIncrementalTriggerKindBackstop           = "backstop"

	RelationshipMaintenanceOutcomeSuccess   = "success"
	RelationshipMaintenanceOutcomeSkipped   = "skipped"
	RelationshipMaintenanceOutcomeError     = "error"
	RelationshipMaintenanceOutcomeContended = "contended"
	RelationshipMaintenanceOutcomeLeaseLost = "lease_lost"

	RelationshipBackstopDriftReasonMissingPhase       = "missing_phase"
	RelationshipBackstopDriftReasonReopenOwed         = "reopen_owed"
	RelationshipBackstopDriftReasonMemoStale          = "memo_stale"
	RelationshipBackstopDriftReasonArgoCDStale        = "argocd_stale"
	RelationshipBackstopDriftReasonCorrelationChanged = "correlation_changed"
)

var relationshipMaintenanceDurationBuckets = []float64{
	0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300,
}

func registerRelationshipMaintenanceInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RelationshipIncrementalTriggerDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_incremental_trigger_duration_seconds",
		metric.WithDescription("Duration of incremental relationship maintenance triggers (#11942 Stage 2B), labeled by trigger_kind (obligation, producer_activation, completion_wake, backstop) and outcome (success, skipped, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(relationshipMaintenanceDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register RelationshipIncrementalTriggerDuration histogram: %w", err)
	}
	if inst.RelationshipBackstopDrift, err = meter.Int64Counter(
		"eshu_dp_relationship_backstop_drift_total",
		metric.WithDescription("Drifted partitions or changed correlation domains repaired by the sharded relationship backstop (#11942 Stage 2B), labeled by closed reason (missing_phase, reopen_owed, memo_stale, argocd_stale, correlation_changed)"),
	); err != nil {
		return fmt.Errorf("register RelationshipBackstopDrift counter: %w", err)
	}
	if inst.RelationshipBackstopShardDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_backstop_shard_duration_seconds",
		metric.WithDescription("Wall time of one sharded relationship backstop shard tick (#11942 Stage 2B), labeled by outcome (success, contended, lease_lost, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(relationshipMaintenanceDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register RelationshipBackstopShardDuration histogram: %w", err)
	}
	return nil
}

// RecordRelationshipIncrementalTrigger records one incremental relationship
// maintenance trigger execution (obligation, producer_activation,
// completion_wake, or backstop). Nil-safe.
func (i *Instruments) RecordRelationshipIncrementalTrigger(
	ctx context.Context,
	triggerKind string,
	outcome string,
	duration time.Duration,
) {
	if i == nil || i.RelationshipIncrementalTriggerDuration == nil {
		return
	}
	i.RelationshipIncrementalTriggerDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributes(
			attribute.String(MetricDimensionTriggerKind, triggerKind),
			attribute.String(MetricDimensionOutcome, outcome),
		),
	)
}

// RecordRelationshipBackstopDrift records drifted partitions or correlation
// repairs observed by the sharded relationship backstop. Nil-safe.
func (i *Instruments) RecordRelationshipBackstopDrift(
	ctx context.Context,
	reason string,
	count int64,
) {
	if i == nil || i.RelationshipBackstopDrift == nil || count <= 0 {
		return
	}
	i.RelationshipBackstopDrift.Add(
		ctx,
		count,
		metric.WithAttributes(attribute.String(MetricDimensionReason, reason)),
	)
}

// RecordRelationshipBackstopShard records one sharded backstop tick duration
// and closed outcome (success, contended, lease_lost, error). Nil-safe.
func (i *Instruments) RecordRelationshipBackstopShard(
	ctx context.Context,
	outcome string,
	duration time.Duration,
) {
	if i == nil || i.RelationshipBackstopShardDuration == nil {
		return
	}
	i.RelationshipBackstopShardDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)),
	)
}
