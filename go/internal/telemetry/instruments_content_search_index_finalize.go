// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

// Closed outcome values of eshu_dp_content_search_index_finalize_runs_total and
// eshu_dp_content_search_index_finalize_duration_seconds (#9964).
const (
	// ContentSearchIndexFinalizeOutcomeSuccess: the pass built the indexes and
	// published ready.
	ContentSearchIndexFinalizeOutcomeSuccess = "success"
	// ContentSearchIndexFinalizeOutcomeSkipped: the trigger held but the pass
	// built nothing: the maintenance gate paused it, another session held the
	// finalizer lock, or the state was already ready under the lock.
	ContentSearchIndexFinalizeOutcomeSkipped = "skipped"
	// ContentSearchIndexFinalizeOutcomeError: a read, the claim, or the build
	// failed; the next poll retries after a backoff.
	ContentSearchIndexFinalizeOutcomeError = "error"
	// ContentSearchIndexFinalizeOutcomeCanceled: shutdown canceled the pass.
	ContentSearchIndexFinalizeOutcomeCanceled = "canceled"
)

func validContentSearchIndexFinalizeOutcome(outcome string) bool {
	switch outcome {
	case ContentSearchIndexFinalizeOutcomeSuccess, ContentSearchIndexFinalizeOutcomeSkipped,
		ContentSearchIndexFinalizeOutcomeError, ContentSearchIndexFinalizeOutcomeCanceled:
		return true
	}
	return false
}

// RecordContentSearchIndexFinalizeRun counts one finalizer pass by closed
// outcome. Unknown outcomes and nil instruments record nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeRun(ctx context.Context, outcome string) {
	if inst == nil || inst.ContentSearchIndexFinalizeRuns == nil || !validContentSearchIndexFinalizeOutcome(outcome) {
		return
	}
	inst.ContentSearchIndexFinalizeRuns.Add(ctx, 1, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
}

// RecordContentSearchIndexFinalizeDuration records the wall time of one build
// attempt by closed outcome. Unknown outcomes and nil instruments record
// nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeDuration(ctx context.Context, outcome string, seconds float64) {
	if inst == nil || inst.ContentSearchIndexFinalizeDuration == nil || !validContentSearchIndexFinalizeOutcome(outcome) {
		return
	}
	inst.ContentSearchIndexFinalizeDuration.Record(ctx, seconds, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
}

// RecordContentSearchIndexFinalizeLastSuccess stores the Unix second of the
// last pass that published ready. Nil instruments record nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeLastSuccess(ctx context.Context, unixSeconds int64) {
	if inst == nil || inst.ContentSearchIndexFinalizeLastSuccess == nil {
		return
	}
	inst.ContentSearchIndexFinalizeLastSuccess.Record(ctx, unixSeconds)
}

// registerContentSearchIndexFinalize appends the #9964 finalizer build span,
// unconditionally at the end and independent of every earlier step.
func registerContentSearchIndexFinalize() {
	spanNames = append(spanNames, contract.SpanContentSearchIndexFinalize)
}

// registerContentSearchIndexFinalizeInstruments registers the reducer's
// content search index finalizer counter, histogram, and gauge (#9964).
func registerContentSearchIndexFinalizeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ContentSearchIndexFinalizeRuns, err = meter.Int64Counter(
		"eshu_dp_content_search_index_finalize_runs_total",
		metric.WithDescription("Reducer content search index finalizer passes whose trigger held (state not ready, content present, queue drained on two consecutive polls), by outcome (success, skipped, error, canceled); ready and still-waiting polls are not counted (#9964)"),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeRuns counter: %w", err)
	}
	if inst.ContentSearchIndexFinalizeDuration, err = meter.Float64Histogram(
		"eshu_dp_content_search_index_finalize_duration_seconds",
		metric.WithDescription("Wall time of one reducer content search index build attempt (claim, trigram index build, ANALYZE, ready publication), by outcome (#9964)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.1, 0.5, 1, 5, 15, 60, 300, 900, 1800, 3600),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeDuration histogram: %w", err)
	}
	if inst.ContentSearchIndexFinalizeLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_content_search_index_finalize_last_success_unixtime",
		metric.WithDescription("Unix second of the last reducer content search index finalizer pass that published the substring indexes ready (#9964)"),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeLastSuccess gauge: %w", err)
	}
	return nil
}
