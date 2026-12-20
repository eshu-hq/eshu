// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"log"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// startTargetedMaintenanceSpan opens the pass span. Without a tracer it
// installs a non-recording span, so the pass never writes status or
// attributes onto a span its caller's context carries.
func startTargetedMaintenanceSpan(ctx context.Context, tracer trace.Tracer) (context.Context, trace.Span, func()) {
	if tracer == nil {
		span := trace.SpanFromContext(context.Background())
		return trace.ContextWithSpan(ctx, span), span, func() {}
	}
	ctx, span := tracer.Start(ctx, "relationship.backfill_deferred_targeted")
	return ctx, span, func() { span.End() }
}

// recordTargetedMaintenance emits the pass's metrics, span status and
// completion log. The pass outcome is "completed" or the error's reason.
func recordTargetedMaintenance(
	ctx context.Context,
	span trace.Span,
	instruments *telemetry.Instruments,
	start time.Time,
	requested []backfill.ScopeGenerationPartition,
	result TargetedMaintenanceResult,
	err error,
) {
	duration := time.Since(start).Seconds()
	passOutcome := "completed"
	if err != nil {
		passOutcome = TargetedMaintenanceReason(err)
		// A typed refusal is a designed hold the consumer retries, not a
		// trace error; only an untyped failure is.
		if passOutcome == "error" {
			span.RecordError(err)
			span.SetStatus(codes.Error, passOutcome)
		}
	}
	counts := make(map[TargetedMaintenanceOutcomeKind]int)
	for _, outcome := range result.Outcomes {
		if err != nil && outcome.Kind == TargetedMaintenanceRetry {
			// A refused pass holds its applicable owed partitions; they are
			// not retries of a pass that ran.
			continue
		}
		counts[outcome.Kind]++
	}
	if instruments != nil {
		// The duration histogram carries the pass outcome (its count is the
		// pass count); outcomes_total counts owed partitions only.
		instruments.DeferredBackfillTargetedDuration.Record(ctx, duration,
			metric.WithAttributes(telemetry.AttrOutcome(passOutcome)))
		for kind, count := range counts {
			instruments.DeferredBackfillTargetedOutcomes.Add(ctx, int64(count),
				metric.WithAttributes(telemetry.AttrOutcome(string(kind))))
		}
		for domain, count := range result.Reopened {
			instruments.DeferredBackfillTargetedReopened.Add(ctx, int64(count),
				metric.WithAttributes(telemetry.AttrDomain(domain)))
		}
		instruments.DeferredBackfillTargetedInboundRows.Add(ctx, result.InboundRows)
		instruments.DeferredBackfillTargetedInboundBytes.Add(ctx, result.InboundBytes)
	}
	span.SetAttributes(
		attribute.String("outcome", passOutcome),
		attribute.Int("owed_partition_count", len(requested)),
		attribute.Int("published_owed_count", counts[TargetedMaintenancePublished]),
		attribute.Int("not_active_owed_count", counts[TargetedMaintenanceNotActive]),
		attribute.Int("inapplicable_owed_count", counts[TargetedMaintenanceInapplicable]),
		attribute.Int("retry_owed_count", counts[TargetedMaintenanceRetry]),
		attribute.Int("promoted_partition_count", len(result.Promoted)),
		attribute.Int("loaded_partition_count", len(result.Loaded)),
		attribute.Int("affected_partition_count", len(result.Affected)),
		attribute.Int("evidence_fact_count", result.EvidenceFacts),
		attribute.Int("remote_state_evidence_fact_count", result.RemoteStateEvidenceFacts),
		attribute.Int("published_count", result.Published),
		attribute.Int64("inbound_rows", result.InboundRows),
		attribute.Int64("inbound_bytes", result.InboundBytes),
		attribute.Int("owed_recorded", result.OwedRecorded),
		attribute.Float64("owed_seconds", result.OwedSeconds),
		attribute.Int("parked_partition_count", len(result.Parked)),
	)
	log.Printf(
		"deferred_backfill_targeted_completed outcome=%s owed=%d published_owed=%d not_active=%d inapplicable=%d retry=%d promoted=%d loaded_partitions=%d affected_partitions=%d snapshot_conflicts=%d evidence_facts=%d remote_state_evidence_facts=%d published=%d inbound_rows=%d inbound_bytes=%d skip_set_unavailable=%t owed_recorded=%d owed_seconds=%.3f duration_s=%.2f parked_partitions=%d",
		passOutcome, len(requested), counts[TargetedMaintenancePublished], counts[TargetedMaintenanceNotActive],
		counts[TargetedMaintenanceInapplicable], counts[TargetedMaintenanceRetry], len(result.Promoted),
		len(result.Loaded), len(result.Affected), len(result.SnapshotConflicts), result.EvidenceFacts, result.RemoteStateEvidenceFacts,
		result.Published, result.InboundRows, result.InboundBytes, result.SkipSetUnavailable,
		result.OwedRecorded, result.OwedSeconds, duration, len(result.Parked),
	)
}
