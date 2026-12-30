// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func (r *Runner) recordCodeCallCycle(
	ctx context.Context,
	key model.AcceptanceKey,
	generationID string,
	writtenRows int,
	writtenGroups int,
	startedAt time.Time,
	timing worker.PartitionProcessResult,
) error {
	duration := time.Since(startedAt).Seconds()
	if r.Instruments != nil {
		attrs := metric.WithAttributes(telemetry.AttrDomain(reducercontract.DomainCodeCalls))
		r.Instruments.CanonicalWriteDuration.Record(ctx, duration, attrs)
		r.Instruments.CanonicalWrites.Add(ctx, int64(writtenRows), attrs)
	}

	if r.Logger != nil {
		logAttrs := make([]any, 0, 11+len(telemetry.AcceptanceAttrs(key.ScopeID, key.AcceptanceUnitID, key.SourceRunID, generationID)))
		for _, attr := range telemetry.AcceptanceAttrs(key.ScopeID, key.AcceptanceUnitID, key.SourceRunID, generationID) {
			logAttrs = append(logAttrs, attr)
		}
		logAttrs = append(
			logAttrs,
			slog.Int("written_rows", writtenRows),
			slog.Int("submitted_rows", timing.CodeCallSubmittedRows),
			slog.Int("matched_rows", timing.CodeCallMatchedRows),
			slog.Int("written_groups", writtenGroups),
			slog.Float64("duration_seconds", duration),
			slog.Float64("intent_wait_seconds", timing.MaxIntentWaitSeconds),
			slog.Float64("blocked_intent_wait_seconds", timing.MaxBlockedIntentWaitSeconds),
			slog.Float64("processing_duration_seconds", timing.ProcessingDurationSeconds),
			slog.Float64("retract_duration_seconds", timing.RetractDurationSeconds),
			slog.Float64("write_duration_seconds", timing.WriteDurationSeconds),
			slog.Float64("mark_completed_duration_seconds", timing.MarkCompletedDurationSeconds),
			slog.Float64("selection_duration_seconds", timing.SelectionDurationSeconds),
			slog.Float64("selection_candidate_load_duration_seconds", timing.SelectionPhases.CandidateLoadSeconds),
			slog.Float64("selection_acceptance_prefetch_duration_seconds", timing.SelectionPhases.AcceptancePrefetchSeconds),
			slog.Float64("selection_readiness_prefetch_duration_seconds", timing.SelectionPhases.ReadinessPrefetchSeconds),
			slog.Float64("selection_refresh_fence_duration_seconds", timing.SelectionPhases.RefreshFenceCheckSeconds),
			slog.Float64("lease_claim_duration_seconds", timing.LeaseClaimDurationSeconds),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
		r.Logger.InfoContext(ctx, "code call projection cycle completed", logAttrs...)
	}

	return nil
}

func (r *Runner) recordCodeCallTiming(ctx context.Context, result worker.PartitionProcessResult) {
	if r.Instruments == nil {
		return
	}
	if result.MaxIntentWaitSeconds > 0 {
		r.Instruments.SharedProjectionIntentWaitDuration.Record(
			ctx,
			result.MaxIntentWaitSeconds,
			metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainCodeCalls),
				telemetry.AttrOutcome("processed"),
			),
		)
	}
	if result.MaxBlockedIntentWaitSeconds > 0 {
		r.Instruments.SharedProjectionIntentWaitDuration.Record(
			ctx,
			result.MaxBlockedIntentWaitSeconds,
			metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainCodeCalls),
				telemetry.AttrOutcome("readiness_blocked"),
			),
		)
	}
	if result.ProcessingDurationSeconds > 0 {
		r.Instruments.SharedProjectionProcessingDuration.Record(
			ctx,
			result.ProcessingDurationSeconds,
			metric.WithAttributes(
				telemetry.AttrDomain(reducercontract.DomainCodeCalls),
				telemetry.AttrOutcome("completed"),
			),
		)
	}
	// Matched-vs-submitted counts (#10938) ride the visit result into the
	// submitted/matched series. A shortfall on an enforced relationship
	// parks the visit via the write error path, so this series stays the
	// verified-write record while the park itself counts on
	// SharedEdgeTargetMiss (writer) and surfaces in the cycle-failure log.
	if result.CodeCallSubmittedRows > 0 {
		attrs := metric.WithAttributes(telemetry.AttrDomain(reducercontract.DomainCodeCalls))
		r.Instruments.CodeCallEdgeSubmittedRows.Add(ctx, int64(result.CodeCallSubmittedRows), attrs)
		r.Instruments.CodeCallEdgeMatchedRows.Add(ctx, int64(result.CodeCallMatchedRows), attrs)
	}
	worker.RecordStepDurations(ctx, r.Instruments, reducercontract.DomainCodeCalls, result)
}

func (r *Runner) recordCodeCallCycleFailure(ctx context.Context, err error, duration float64) {
	if r.Logger == nil {
		return
	}

	failureClass := "code_call_projection_cycle_error"
	if reducercontract.IsRetryable(err) {
		failureClass = "code_call_projection_retryable"
	}

	logAttrs := make([]any, 0, 6)
	for _, attr := range telemetry.DomainAttrs(string(reducercontract.DomainCodeCalls), "") {
		logAttrs = append(logAttrs, attr)
	}
	logAttrs = append(
		logAttrs,
		slog.Float64("duration_seconds", duration),
		slog.Bool("retryable", reducercontract.IsRetryable(err)),
		log.Err(err),
		telemetry.FailureClassAttr(failureClass),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
	r.Logger.ErrorContext(ctx, "code call projection cycle failed", logAttrs...)
}

func (r *Runner) validate() error {
	if r.IntentReader == nil {
		return errors.New("code call projection runner: intent reader is required")
	}
	if r.LeaseManager == nil {
		return errors.New("code call projection runner: lease manager is required")
	}
	if r.EdgeWriter == nil {
		return errors.New("code call projection runner: edge writer is required")
	}
	if r.AcceptedGen == nil {
		return errors.New("code call projection runner: accepted generation lookup is required")
	}
	return nil
}
