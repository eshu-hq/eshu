// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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
