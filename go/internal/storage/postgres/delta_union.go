// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const deltaUnionTargetQuery = deltachain.TargetQuery

type deltaUnionCommits = deltachain.Commits

func deltaUnionCommitsFor(baseline, unionBase string) deltaUnionCommits {
	return deltachain.CommitsFor(baseline, unionBase)
}

// WithLogger returns a copy that logs one line per delta-base union decision.
// A nil logger disables the log; instruments and spans are unaffected.
func (s FactStore) WithLogger(logger *slog.Logger) *FactStore {
	s.logger = logger
	return &s
}

// resolveDeltaUnionBase resolves the root base full generation for (scopeID,
// generationID), returning wantUnion false for full generations and legacy
// unfenced deltas without a recorded baseline.
func (s FactStore) resolveDeltaUnionBase(
	ctx context.Context,
	scopeID string,
	generationID string,
) (baseGenerationID string, commits deltachain.Commits, wantUnion bool, err error) {
	chain, target, want, err := s.resolveDeltaUnionChain(ctx, scopeID, generationID)
	if err != nil || !want {
		return "", target.Commits, false, err
	}
	return chain[0].GenerationID, target.Commits, true, nil
}

// resolveDeltaUnionChain reads target metadata and resolves the verified
// chronological lineage [F, D1, ..., Dk] without loading any base fact_records
// rows. Legacy cumulative deltas resolve [F, Dk] via BaseQuery; incremental
// deltas resolve [F, D1, ..., Dk] via ChainQuery and probe retention events
// for every superseded link in [F..D(k-1)].
func (s FactStore) resolveDeltaUnionChain(
	ctx context.Context,
	scopeID string,
	generationID string,
) (chain []deltachain.Link, target deltachain.Target, wantUnion bool, err error) {
	if s.database == nil {
		return nil, deltachain.Target{}, false, fmt.Errorf("fact store database is required")
	}
	target, err = deltachain.ReadTarget(ctx, s.database, scopeID, generationID)
	if err != nil {
		return nil, deltachain.Target{}, false, err
	}
	chain, wantUnion, err = s.resolveDeltaChainForTarget(ctx, scopeID, generationID, target)
	return chain, target, wantUnion, err
}

func (s FactStore) resolveDeltaChainForTarget(
	ctx context.Context,
	scopeID string,
	generationID string,
	target deltachain.Target,
) ([]deltachain.Link, bool, error) {
	if !target.NeedsChainResolution() {
		return nil, false, nil
	}
	if !target.DeltaIncremental {
		baseID, err := s.resolveDeltaBaseAtCommit(ctx, scopeID, generationID, target.Commits)
		if err != nil {
			return nil, false, err
		}
		return []deltachain.Link{
			{GenerationID: baseID, IsDelta: false},
			{GenerationID: generationID, IsDelta: true},
		}, true, nil
	}
	links, refused, _, err := deltachain.Resolve(ctx, s.database, s.logger, scopeID, generationID, target.Commits)
	if err != nil {
		return nil, false, err
	}
	if refused != nil {
		return nil, false, refused
	}
	return links, true, nil
}

// listFactsUnionChain loads and sequentially folds a verified delta chain
// [F, D1, ..., Dk] over its root base full generation F using
// facts.OverlayDeltaChain. Every prior link [F, D1, ..., D(k-1)] must return
// at least one fact row; an empty link fails closed with DeltaBaseMissingError.
func (s FactStore) listFactsUnionChain(
	ctx context.Context,
	scopeID string,
	generationID string,
	chain []deltachain.Link,
	commits deltachain.Commits,
	delta []facts.Envelope,
	successOutcome projector.DeltaUnionOutcome,
) ([]facts.Envelope, projector.DeltaUnionOutcome, error) {
	if len(chain) < 2 {
		s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
		return nil, "", deltachain.BaseMissing(scopeID, generationID, commits)
	}
	if successOutcome == "" {
		successOutcome = projector.DeltaUnionBaseFound
	}
	base, err := s.listFactsGeneration(ctx, scopeID, chain[0].GenerationID)
	if err != nil {
		return nil, "", err
	}
	if len(base) == 0 {
		s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
		return nil, "", deltachain.BaseMissing(scopeID, generationID, commits)
	}

	priorFactCount := len(base)
	deltaLayers := make([][]facts.Envelope, 0, len(chain)-1)
	allDeltaScopesValid := true
	for _, mid := range chain[1 : len(chain)-1] {
		midFacts, err := s.listFactsGeneration(ctx, scopeID, mid.GenerationID)
		if err != nil {
			return nil, "", err
		}
		if len(midFacts) == 0 {
			s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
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
		if s.logger != nil {
			s.logger.WarnContext(ctx, "projector delta union scope mismatch: generation resolves as delta with a baseline but carries no delta_generation repository fact; the projector refuses the additive overlay",
				log.ScopeID(scopeID),
				slog.String("generation_id", generationID),
				slog.Int("base_fact_count", priorFactCount),
				slog.Int("delta_fact_count", len(delta)),
				slog.Int("union_fact_count", len(merged)),
			)
		}
		s.recordDeltaUnion(ctx, scopeID, generationID, commits, projector.DeltaUnionScopeMismatch,
			priorFactCount, len(delta), len(merged))
		return merged, projector.DeltaUnionScopeMismatch, nil
	}

	merged, err := facts.OverlayDeltaChain(base, deltaLayers)
	if err != nil {
		return nil, "", err
	}
	s.recordDeltaUnion(ctx, scopeID, generationID, commits, successOutcome,
		priorFactCount, len(delta), len(merged))
	return merged, successOutcome, nil
}

// recordDeltaUnion counts one union or fast-path decision, records its fact
// counts, adds a span event to the active projection span, and logs one line.
func (s FactStore) recordDeltaUnion(
	ctx context.Context,
	scopeID string,
	generationID string,
	commits deltachain.Commits,
	outcome projector.DeltaUnionOutcome,
	baseCount int,
	deltaCount int,
	unionCount int,
) {
	detached := context.WithoutCancel(ctx)
	if s.instruments != nil {
		if s.instruments.ProjectorDeltaUnion != nil {
			s.instruments.ProjectorDeltaUnion.Add(detached, 1, metric.WithAttributes(
				telemetry.AttrOutcome(string(outcome)),
			))
		}
		if s.instruments.ProjectorDeltaUnionFacts != nil {
			histogram := s.instruments.ProjectorDeltaUnionFacts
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
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(detached, "projector delta union fact load",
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

func (s FactStore) recordDeltaUnionRefused(
	ctx context.Context,
	scopeID string,
	generationID string,
	commits deltachain.Commits,
	deltaCount int,
) {
	s.recordDeltaUnion(ctx, scopeID, generationID, commits,
		projector.DeltaUnionBaseMissingRefused, 0, deltaCount, 0)
}
