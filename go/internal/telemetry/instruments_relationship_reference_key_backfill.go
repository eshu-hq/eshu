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

// Closed outcome values for eshu_dp_relationship_reference_key_backfill_passes_total
// and eshu_dp_relationship_reference_key_backfill_duration_seconds (#12019).
const (
	RelationshipReferenceKeyBackfillOutcomeContended  = "contended"
	RelationshipReferenceKeyBackfillOutcomeFailed     = "failed"
	RelationshipReferenceKeyBackfillOutcomeIncomplete = "incomplete"
	RelationshipReferenceKeyBackfillOutcomeReady      = "ready"
	RelationshipReferenceKeyBackfillOutcomeRevoked    = "revoked"
)

func registerRelationshipReferenceKeyBackfillInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RelationshipReferenceKeyBackfillPasses, err = meter.Int64Counter(
		"eshu_dp_relationship_reference_key_backfill_passes_total",
		metric.WithDescription("Relationship reference candidate key backfill passes by closed outcome: contended, failed, incomplete, ready, revoked (#12019)"),
	); err != nil {
		return fmt.Errorf("register RelationshipReferenceKeyBackfillPasses counter: %w", err)
	}
	if inst.RelationshipReferenceKeyBackfillDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_reference_key_backfill_duration_seconds",
		metric.WithDescription("Wall time of one relationship reference candidate key backfill election and pass, by outcome (#12019)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300),
	); err != nil {
		return fmt.Errorf("register RelationshipReferenceKeyBackfillDuration histogram: %w", err)
	}
	if inst.RelationshipReferenceKeyBackfillReady, err = meter.Int64Gauge(
		"eshu_dp_relationship_reference_key_backfill_ready",
		metric.WithDescription("One when the relationship_reference_candidate_keys_v3 ready marker is present after an elected successful pass, zero otherwise (#12019, #12533)"),
	); err != nil {
		return fmt.Errorf("register RelationshipReferenceKeyBackfillReady gauge: %w", err)
	}
	if inst.RelationshipReferenceKeyBackfillOrphans, err = meter.Int64Gauge(
		"eshu_dp_relationship_reference_key_backfill_orphans",
		metric.WithDescription("Remaining orphan rows in relationship_reference_candidate_keys observed during Pass 3 verification sweeps; reaches zero when the ready marker is stamped (#12019)"),
	); err != nil {
		return fmt.Errorf("register RelationshipReferenceKeyBackfillOrphans gauge: %w", err)
	}
	if inst.RelationshipReferenceKeyBackfillLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_relationship_reference_key_backfill_last_success_unixtime",
		metric.WithDescription("Unix second of the last successful elected relationship reference candidate key backfill pass (#12019)"),
	); err != nil {
		return fmt.Errorf("register RelationshipReferenceKeyBackfillLastSuccess gauge: %w", err)
	}
	return nil
}

// RecordRelationshipReferenceKeyBackfillPass records one relationship reference
// candidate key backfill election/pass attempt. Ready, orphans, and last-success
// gauges are updated only on elected successful passes so contention and failures
// do not overwrite the last known state. Nil-safe.
func (i *Instruments) RecordRelationshipReferenceKeyBackfillPass(
	ctx context.Context,
	outcome string,
	duration time.Duration,
	electedSucceeded bool,
	ready bool,
	orphansRemaining int64,
	recordOrphans bool,
) {
	if i == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome))
	if i.RelationshipReferenceKeyBackfillPasses != nil {
		i.RelationshipReferenceKeyBackfillPasses.Add(ctx, 1, attrs)
	}
	if i.RelationshipReferenceKeyBackfillDuration != nil {
		i.RelationshipReferenceKeyBackfillDuration.Record(ctx, duration.Seconds(), attrs)
	}
	if !electedSucceeded {
		return
	}
	if i.RelationshipReferenceKeyBackfillLastSuccess != nil {
		i.RelationshipReferenceKeyBackfillLastSuccess.Record(ctx, time.Now().Unix())
	}
	if i.RelationshipReferenceKeyBackfillReady != nil {
		var readyValue int64
		if ready {
			readyValue = 1
		}
		i.RelationshipReferenceKeyBackfillReady.Record(ctx, readyValue)
	}
	if recordOrphans && i.RelationshipReferenceKeyBackfillOrphans != nil {
		i.RelationshipReferenceKeyBackfillOrphans.Record(ctx, orphansRemaining)
	}
}
