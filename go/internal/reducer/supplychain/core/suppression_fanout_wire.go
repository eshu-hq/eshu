// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// The suppression diff's operator signals: its counters, its span, its log
// line, and the result sub-signals.

// suppressionDiffSpanForWrite opens the diff span for a write whose
// generation carries suppressions, and returns a no-op span otherwise, so
// KEV, EPSS and advisory passes add no span. The write ignores the returned
// context; it exists so the diff attributes land on one span.
func suppressionDiffSpanForWrite(
	h SupplyChainImpactHandler,
	ctx context.Context,
	intent reducercontract.Intent,
	write writer.SupplyChainImpactWrite,
) (context.Context, trace.Span) {
	if !slices.Contains(write.ScopeFactKinds, chain.VulnerabilitySuppressionFactKind) {
		return ctx, trace.SpanFromContext(context.Background())
	}
	return h.startSuppressionDiffSpan(ctx, intent)
}

// finishSuppressionDiffSpan records the decided report on the span and ends
// it. It is safe on the no-op span.
func finishSuppressionDiffSpan(span trace.Span, rep writer.SuppressionDiffReport) {
	if rep.Decided() {
		span.SetAttributes(
			attribute.String("action", string(rep.Action)),
			attribute.String("baseline", rep.Baseline),
			attribute.Int("diff_rows", rep.Rows),
			attribute.Int("changed_cve_ids", len(rep.CveIDs)),
			attribute.Int("no_identity_scope_rows", rep.NoIdentityScope),
			attribute.Int("walk_truncated", rep.WalkTruncated),
			attribute.Int("statements", rep.Statements),
			attribute.Float64("duration_seconds", rep.Duration.Seconds()),
		)
	}
	span.End()
}

func (h SupplyChainImpactHandler) startSuppressionDiffSpan(ctx context.Context, intent reducercontract.Intent) (context.Context, trace.Span) {
	if h.Tracer == nil {
		// A no-op span: ending it must never end the caller's span.
		return ctx, trace.SpanFromContext(context.Background())
	}
	return h.Tracer.Start(ctx, telemetry.SpanSupplyChainImpactSuppressionDiff, trace.WithAttributes(
		attribute.String("scope_id", intent.ScopeID),
		attribute.String("generation_id", intent.GenerationID),
	))
}

// countSuppressionDiff records one diff decision. A non-positive n or a
// missing instrument records nothing, like the fan-out counters.
func (h SupplyChainImpactHandler) countSuppressionDiff(ctx context.Context, action, baseline string, n int64) {
	if n <= 0 || h.Instruments == nil || h.Instruments.SupplyChainSuppressionDiffTotal == nil {
		return
	}
	if action == "" {
		action = string(writer.SuppressionDiffSkipKind)
	}
	if baseline == "" {
		baseline = writer.SuppressionBaselineNone
	}
	h.Instruments.SupplyChainSuppressionDiffTotal.Add(ctx, n, metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		attribute.String("outcome", action),
		attribute.String("baseline", baseline),
	))
}

func (h SupplyChainImpactHandler) observeSuppressionDiffDuration(ctx context.Context, rep writer.SuppressionDiffReport) {
	if h.Instruments == nil || h.Instruments.SupplyChainSuppressionDiffDuration == nil {
		return
	}
	h.Instruments.SupplyChainSuppressionDiffDuration.Record(ctx, rep.Duration.Seconds(), metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		attribute.String("outcome", string(rep.Action)),
	))
}

// emitSuppressionDiff records the pass's diff counters and its one summary
// log line. A pass that never reached a decision records nothing.
func (h SupplyChainImpactHandler) emitSuppressionDiff(ctx context.Context, intent reducercontract.Intent, rep writer.SuppressionDiffReport) {
	if !rep.Decided() {
		return
	}
	h.countSuppressionDiff(ctx, string(rep.Action), rep.Baseline, 1)
	h.observeSuppressionDiffDuration(ctx, rep)
	if rep.WalkTruncated > 0 && h.Instruments != nil && h.Instruments.SupplyChainSuppressionWalkTruncatedTotal != nil {
		h.Instruments.SupplyChainSuppressionWalkTruncatedTotal.Add(ctx, int64(rep.WalkTruncated), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
			attribute.String("baseline", rep.Baseline),
		))
	}
	if rep.NoIdentityScope > 0 && h.Instruments != nil && h.Instruments.SupplyChainSuppressionNoIdentityScopeTotal != nil {
		h.Instruments.SupplyChainSuppressionNoIdentityScopeTotal.Add(ctx, int64(rep.NoIdentityScope), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		))
	}
	if h.Logger == nil {
		return
	}
	h.Logger.InfoContext(ctx, "supply chain impact suppression diff",
		slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
		slog.String("scope_id", intent.ScopeID),
		slog.String("generation_id", intent.GenerationID),
		slog.String("intent_id", intent.IntentID),
		slog.String("action", string(rep.Action)),
		slog.String("baseline", rep.Baseline),
		slog.Int("diff_rows", rep.Rows),
		slog.Int("changed_cve_ids", len(rep.CveIDs)),
		slog.Int("no_identity_scope_rows", rep.NoIdentityScope),
		slog.Int("walk_truncated", rep.WalkTruncated),
		slog.Int("statements", rep.Statements),
		slog.String("duration", rep.Duration.String()),
	)
}

// countSuppressionDiffFailClosed counts the writer's invariant fail-closed
// answer when the write fails with it: the runtime guard defers a pending
// generation before any handler runs, so reaching the writer means that
// guard was bypassed or is not wired. It fires only for a write whose
// generation carried suppressions; the writer never reads a generation
// otherwise.
func (h SupplyChainImpactHandler) countSuppressionDiffFailClosed(ctx context.Context, write writer.SupplyChainImpactWrite, err error) {
	var notActive reducercontract.GenerationNotYetActiveError
	if !errors.As(err, &notActive) {
		return
	}
	if !slices.Contains(write.ScopeFactKinds, chain.VulnerabilitySuppressionFactKind) {
		return
	}
	h.countSuppressionDiff(ctx, string(writer.SuppressionDiffDeferUnactivated), writer.SuppressionBaselineNone, 1)
}

// writeFindingsWithSuppressionDiff runs the writer under the suppression-diff
// span and reports the diff outcome. A write error also records the fail-closed
// diff counter before the caller maps it, so Handle stays under the funlen cap.
// A committed write also records the #10972 pass outcome here, right after the
// commit, so a pass whose fan-out later fails is still counted once.
func (h SupplyChainImpactHandler) writeFindingsWithSuppressionDiff(ctx context.Context, intent reducercontract.Intent, loaded evidence.SupplyChainImpactLoadedEvidence, write writer.SupplyChainImpactWrite) (writer.SupplyChainImpactWriteResult, error) {
	diffCtx, diffSpan := suppressionDiffSpanForWrite(h, ctx, intent, write)
	writeResult, err := h.Writer.WriteSupplyChainImpactFindings(diffCtx, write)
	h.emitSuppressionDiff(ctx, intent, writeResult.SuppressionDiff)
	h.emitAffectedProductDiff(ctx, intent, writeResult.AffectedProductDiff)
	finishSuppressionDiffSpan(diffSpan, writeResult.SuppressionDiff)
	if err != nil {
		h.countSuppressionDiffFailClosed(ctx, write, err)
		h.countGoEvidenceRecheckAbort(ctx, err)
		return writeResult, fmt.Errorf("write supply chain impact findings: %w", err)
	}
	h.emitStaleCopyRepairs(ctx, writeResult.StaleCopyRepairs)
	h.emitPassOutcome(ctx, intent, loaded, writeResult)
	return writeResult, nil
}
