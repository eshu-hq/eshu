// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	projector "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Base-missing reindex outcomes label
// eshu_dp_projector_delta_base_missing_reindex_total. The set is closed so the
// label stays bounded.
const (
	baseMissingReindexRequested               = "requested"
	baseMissingReindexFailed                  = "failed"
	baseMissingReindexIncomplete              = "incomplete"
	baseMissingReindexSkippedUnsupportedScope = "skipped_unsupported_scope"
)

// requestDeltaBaseMissingReindex records a per-repository reindex watermark
// for a base-missing refusal's scope, routing the refusal to the forced-full
// path: the git selector's next reconcile decision forces the full re-parse
// that restores the base (decideReindex, #7620). Only git default-branch
// scopes can carry such a watermark (recovery.IsGitDefaultBranchScope,
// shared with the refinalize path); other scopes rely on their own
// collector's next full generation.
//
// It runs after the refusal mark, as its own statement reusing the
// refinalize path's RequestReindexQuery semantics: a watermark failure never
// un-marks the refusal, and the next sync's delta refuses again and retries
// the watermark, so a transient failure self-heals instead of leaving the
// scope delta-active without a repair request.
//
// Every call counts exactly one outcome on
// eshu_dp_projector_delta_base_missing_reindex_total (requested, failed,
// incomplete, skipped_unsupported_scope), so a watermark that fails on every
// cycle is visible to operators. Failures also log WARN with the same
// outcome; the queue carries no logger, so this uses the default one.
func (q ProjectorQueue) requestDeltaBaseMissingReindex(ctx context.Context, scopeID string) {
	detached := context.WithoutCancel(ctx)
	if !recovery.IsGitDefaultBranchScope(scopeID) {
		q.recordBaseMissingReindex(detached, baseMissingReindexSkippedUnsupportedScope)
		return
	}
	rows, err := q.database.QueryContext(detached, reset.RequestReindexQuery, []string{scopeID})
	if err != nil {
		q.recordBaseMissingReindex(detached, baseMissingReindexFailed)
		slog.Default().WarnContext(detached, "projector delta base-missing reindex request failed",
			slog.String("scope_id", scopeID),
			slog.String("outcome", baseMissingReindexFailed),
			slog.String("error", err.Error()))
		return
	}
	defer func() { _ = rows.Close() }()
	stored := 0
	for rows.Next() {
		stored++
	}
	if err := rows.Err(); err != nil || stored != 1 {
		q.recordBaseMissingReindex(detached, baseMissingReindexIncomplete)
		attrs := []any{
			slog.String("scope_id", scopeID),
			slog.String("outcome", baseMissingReindexIncomplete),
			slog.Int("watermarks_stored", stored),
		}
		if err != nil {
			attrs = append(attrs, slog.String("error", err.Error()))
		}
		slog.Default().WarnContext(detached, "projector delta base-missing reindex request incomplete", attrs...)
		return
	}
	q.recordBaseMissingReindex(detached, baseMissingReindexRequested)
}

// recordBaseMissingReindex counts one reindex-request outcome. Nil
// instruments are a no-op.
func (q ProjectorQueue) recordBaseMissingReindex(ctx context.Context, outcome string) {
	if q.Instruments == nil || q.Instruments.ProjectorDeltaBaseMissingReindex == nil {
		return
	}
	q.Instruments.ProjectorDeltaBaseMissingReindex.Add(ctx, 1,
		metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}

func recordDeltaBaselineFence(
	ctx context.Context,
	instruments *telemetry.Instruments,
	phase string,
	outcome projector.DeltaBaselineOutcome,
) {
	if instruments == nil || instruments.ProjectorDeltaBaselineFence == nil || !outcome.Counted() {
		return
	}
	instruments.ProjectorDeltaBaselineFence.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		telemetry.AttrPhase(phase),
		telemetry.AttrOutcome(string(outcome)),
	))
}

func logDeltaBaselineRefusal(
	ctx context.Context,
	logger *slog.Logger,
	work projector.ScopeGenerationWork,
	refusal projector.DeltaBaselineRefusal,
) {
	ctx = context.WithoutCancel(ctx)
	activeCommit := refusal.ActiveCommitForLog()
	trace.SpanFromContext(ctx).AddEvent("projector.delta_baseline_refused", trace.WithAttributes(
		attribute.String("fence_phase", refusal.Phase),
		attribute.String("outcome", string(refusal.Outcome)),
		attribute.String("delta_baseline_commit_sha", refusal.State.BaselineCommitSHA),
		attribute.String("delta_union_base_commit_sha", refusal.State.UnionBaseCommitSHA),
		attribute.String("active_commit_sha", activeCommit),
	))
	if logger == nil {
		return
	}
	scopeAttrs := telemetry.ScopeAttrs(work.Scope.ScopeID, work.Generation.GenerationID, work.Scope.SourceSystem)
	attrs := make([]any, 0, len(scopeAttrs)+10)
	for _, attr := range scopeAttrs {
		attrs = append(attrs, attr)
	}
	attrs = append(attrs,
		log.Queue("projector"),
		log.Status("superseded"),
		slog.String("fence_phase", refusal.Phase),
		slog.String("outcome", string(refusal.Outcome)),
		slog.String("delta_baseline_commit_sha", refusal.State.BaselineCommitSHA),
		slog.String("delta_union_base_commit_sha", refusal.State.UnionBaseCommitSHA),
		slog.String("active_commit_sha", activeCommit),
		slog.String("active_generation_id", refusal.State.ActiveGenerationID),
		telemetry.PhaseAttr(telemetry.PhaseProjection),
		telemetry.FailureClassAttr(refusal.FailureClass()),
	)
	if refusal.Outcome == projector.DeltaBaselineRefusedBaseMissing {
		logger.WarnContext(ctx, "projector delta refused before projection: base full generation is missing", attrs...)
		return
	}
	if refusal.Phase == projector.DeltaBaselinePhaseAck {
		logger.ErrorContext(ctx, "projector delta refused at ack after projection: baseline is not the active commit", attrs...)
		return
	}
	logger.WarnContext(ctx, "projector delta refused before projection: baseline is not the active commit", attrs...)
}
