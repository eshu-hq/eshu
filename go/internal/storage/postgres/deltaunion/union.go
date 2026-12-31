// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// GenerationFactLister loads all fact envelopes belonging to a single
// (scopeID, generationID) pair.
type GenerationFactLister func(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error)

// ListFactsUnionChain loads and sequentially folds a verified delta chain
// [F, D1, ..., Dk] over its root base full generation F using
// facts.OverlayDeltaChain. Every prior link [F, D1, ..., D(k-1)] must return
// at least one fact row; an empty link fails closed with DeltaBaseMissingError.
func ListFactsUnionChain(
	ctx context.Context,
	listGeneration GenerationFactLister,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	chain []deltachain.Link,
	commits deltachain.Commits,
	delta []facts.Envelope,
	successOutcome projector.DeltaUnionOutcome,
) ([]facts.Envelope, projector.DeltaUnionOutcome, error) {
	if len(chain) < 2 {
		RecordRefused(ctx, instruments, logger, scopeID, generationID, commits, len(delta))
		return nil, "", deltachain.BaseMissing(scopeID, generationID, commits)
	}
	if successOutcome == "" {
		successOutcome = projector.DeltaUnionBaseFound
	}
	base, err := listGeneration(ctx, scopeID, chain[0].GenerationID)
	if err != nil {
		return nil, "", err
	}
	if len(base) == 0 {
		RecordRefused(ctx, instruments, logger, scopeID, generationID, commits, len(delta))
		return nil, "", deltachain.BaseMissing(scopeID, generationID, commits)
	}

	priorFactCount := len(base)
	deltaLayers := make([][]facts.Envelope, 0, len(chain)-1)
	allDeltaScopesValid := true
	for _, mid := range chain[1 : len(chain)-1] {
		midFacts, err := listGeneration(ctx, scopeID, mid.GenerationID)
		if err != nil {
			return nil, "", err
		}
		if len(midFacts) == 0 {
			RecordRefused(ctx, instruments, logger, scopeID, generationID, commits, len(delta))
			return nil, "", deltachain.BaseMissing(scopeID, generationID, commits)
		}
		priorFactCount += len(midFacts)
		if !facts.ParseDeltaScope(midFacts).IsDelta {
			allDeltaScopesValid = false
		}
		deltaLayers = append(deltaLayers, midFacts)
	}
	if !facts.ParseDeltaScope(delta).IsDelta {
		allDeltaScopesValid = false
	}
	deltaLayers = append(deltaLayers, delta)

	if !allDeltaScopesValid {
		merged := base
		for _, layer := range deltaLayers {
			merged = facts.OverlayDeltaBase(merged, layer, facts.ParseDeltaScope(layer))
		}
		if logger != nil {
			logger.WarnContext(ctx, "projector delta union scope mismatch: generation resolves as delta with a baseline but carries no delta_generation repository fact; the projector refuses the additive overlay",
				log.ScopeID(scopeID),
				slog.String("generation_id", generationID),
				slog.Int("base_fact_count", priorFactCount),
				slog.Int("delta_fact_count", len(delta)),
				slog.Int("union_fact_count", len(merged)),
			)
		}
		RecordDecision(ctx, instruments, logger, scopeID, generationID, commits, projector.DeltaUnionScopeMismatch,
			priorFactCount, len(delta), len(merged))
		return merged, projector.DeltaUnionScopeMismatch, nil
	}

	merged, err := facts.OverlayDeltaChain(base, deltaLayers)
	if err != nil {
		return nil, "", err
	}
	RecordDecision(ctx, instruments, logger, scopeID, generationID, commits, successOutcome,
		priorFactCount, len(delta), len(merged))
	return merged, successOutcome, nil
}

// RecordDecision counts one union or fast-path decision, records its fact
// counts, adds a span event to the active projection span, and logs one line.
func RecordDecision(
	ctx context.Context,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	commits deltachain.Commits,
	outcome projector.DeltaUnionOutcome,
	baseCount int,
	deltaCount int,
	unionCount int,
) {
	detached := context.WithoutCancel(ctx)
	if instruments != nil {
		if instruments.ProjectorDeltaUnion != nil {
			instruments.ProjectorDeltaUnion.Add(detached, 1, metric.WithAttributes(
				telemetry.AttrOutcome(string(outcome)),
			))
		}
		if instruments.ProjectorDeltaUnionFacts != nil {
			histogram := instruments.ProjectorDeltaUnionFacts
			outcomeAttr := telemetry.AttrOutcome(string(outcome))
			if outcome == projector.DeltaUnionFastPath {
				histogram.Record(detached, int64(deltaCount), metric.WithAttributes(
					outcomeAttr, attribute.String(telemetry.MetricDimensionKind, "delta"),
				))
			} else {
				histogram.Record(detached, int64(baseCount), metric.WithAttributes(
					outcomeAttr, attribute.String(telemetry.MetricDimensionKind, "base"),
				))
				histogram.Record(detached, int64(deltaCount), metric.WithAttributes(
					outcomeAttr, attribute.String(telemetry.MetricDimensionKind, "delta"),
				))
				histogram.Record(detached, int64(unionCount), metric.WithAttributes(
					outcomeAttr, attribute.String(telemetry.MetricDimensionKind, "union"),
				))
			}
		}
	}
	trace.SpanFromContext(ctx).AddEvent("projector.delta_union", trace.WithAttributes(
		attribute.String(telemetry.MetricDimensionOutcome, string(outcome)),
		attribute.String("scope_id", scopeID),
		attribute.String("generation_id", generationID),
		attribute.Int("base_fact_count", baseCount),
		attribute.Int("delta_fact_count", deltaCount),
		attribute.Int("union_fact_count", unionCount),
		attribute.String("delta_baseline_commit_sha", commits.Baseline),
		attribute.String("delta_union_base_commit_sha", commits.UnionBase),
		attribute.Bool("chained", commits.Chained()),
	))
	if logger == nil {
		return
	}
	logger.InfoContext(detached, "projector delta union fact load",
		log.ScopeID(scopeID),
		slog.String("generation_id", generationID),
		slog.String("outcome", string(outcome)),
		slog.Int("base_fact_count", baseCount),
		slog.Int("delta_fact_count", deltaCount),
		slog.Int("union_fact_count", unionCount),
		slog.String("delta_baseline_commit_sha", commits.Baseline),
		slog.String("delta_union_base_commit_sha", commits.UnionBase),
		slog.Bool("chained", commits.Chained()),
	)
}

// RecordRefused counts one fail-closed base-missing delta-union refusal.
func RecordRefused(
	ctx context.Context,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	commits deltachain.Commits,
	deltaCount int,
) {
	RecordDecision(ctx, instruments, logger, scopeID, generationID, commits,
		projector.DeltaUnionBaseMissingRefused, 0, deltaCount, 0)
}
