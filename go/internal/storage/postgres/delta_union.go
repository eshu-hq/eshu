// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// deltaUnionTargetQuery reads the claimed generation's delta identity, live
// lifecycle status, incremental flag, and scope active generation pointer by
// primary key. Both commit columns come back raw; the union base resolves at
// COALESCE(union base, baseline) in Go (deltaUnionCommitsFor). A missing row
// yields no rows; the caller then loads without a union.
const deltaUnionTargetQuery = `
SELECT g.is_delta,
       COALESCE(g.delta_baseline_commit_sha, ''),
       COALESCE(g.delta_union_base_commit_sha, ''),
       COALESCE(g.payload ->> 'delta_incremental', '') = 'true',
       g.status,
       COALESCE(s.active_generation_id, '')
FROM scope_generations AS g
LEFT JOIN ingestion_scopes AS s
  ON s.scope_id = g.scope_id
WHERE g.scope_id = $1
  AND g.generation_id = $2
`

// deltaUnionTarget is one claimed generation's live delta metadata.
type deltaUnionTarget struct {
	isDelta            bool
	deltaIncremental   bool
	commits            deltaUnionCommits
	status             string
	activeGenerationID string
}

func (t deltaUnionTarget) needsChainResolution() bool {
	return t.isDelta && (t.deltaIncremental || t.commits.Baseline != "")
}

// deltaUnionCommits names the two commits a delta records (#8780): Baseline,
// its #7319 fence commit (the active commit when it was diffed), and
// UnionBase, the commit its base full generation resolves at.
type deltaUnionCommits struct {
	Baseline  string
	UnionBase string
}

// deltaUnionCommitsFor builds the commits from the raw columns, resolving the
// union base at COALESCE(union base, baseline). The fallback is sound for a
// delta stored before the union-base column existed: only a delta diffed from
// an active full could activate then, so its baseline is its base full's
// commit.
func deltaUnionCommitsFor(baseline, unionBase string) deltaUnionCommits {
	baseline, unionBase = strings.TrimSpace(baseline), strings.TrimSpace(unionBase)
	if unionBase == "" {
		unionBase = baseline
	}
	return deltaUnionCommits{Baseline: baseline, UnionBase: unionBase}
}

// chained reports that the delta was diffed over a prior delta in the chain:
// the active commit at diff time was not its union base's commit. An active
// delta at the union base's own commit cannot exist, because a full at the
// active delta's head that activated would be the active generation, so the
// inequality is exact.
func (c deltaUnionCommits) chained() bool {
	return c.UnionBase != "" && c.UnionBase != c.Baseline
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
) (baseGenerationID string, commits deltaUnionCommits, wantUnion bool, err error) {
	chain, target, want, err := s.resolveDeltaUnionChain(ctx, scopeID, generationID)
	if err != nil || !want {
		return "", target.commits, false, err
	}
	return chain[0].generationID, target.commits, true, nil
}

// resolveDeltaUnionChain reads target metadata and resolves the verified
// chronological lineage [F, D1, ..., Dk] without loading any base fact_records
// rows. Legacy cumulative deltas resolve [F, Dk] via deltaUnionBaseQuery;
// incremental deltas resolve [F, D1, ..., Dk] via deltaUnionChainQuery and
// probe generation_retention_events for every superseded link in [F..D(k-1)].
func (s FactStore) resolveDeltaUnionChain(
	ctx context.Context,
	scopeID string,
	generationID string,
) (chain []deltaChainLink, target deltaUnionTarget, wantUnion bool, err error) {
	if s.database == nil {
		return nil, deltaUnionTarget{}, false, fmt.Errorf("fact store database is required")
	}
	target, err = s.readDeltaUnionTarget(ctx, scopeID, generationID)
	if err != nil {
		return nil, deltaUnionTarget{}, false, err
	}
	chain, wantUnion, err = s.resolveDeltaChainForTarget(ctx, scopeID, generationID, target)
	return chain, target, wantUnion, err
}

func (s FactStore) resolveDeltaChainForTarget(
	ctx context.Context,
	scopeID string,
	generationID string,
	target deltaUnionTarget,
) ([]deltaChainLink, bool, error) {
	if !target.needsChainResolution() {
		return nil, false, nil
	}
	if !target.deltaIncremental {
		baseID, err := s.resolveDeltaBaseAtCommit(ctx, scopeID, generationID, target.commits)
		if err != nil {
			return nil, false, err
		}
		return []deltaChainLink{
			{generationID: baseID, isDelta: false},
			{generationID: generationID, isDelta: true},
		}, true, nil
	}
	links, refused, _, err := resolveDeltaChainWithQueryer(ctx, s.database, s.logger, scopeID, generationID, target.commits)
	if err != nil {
		return nil, false, err
	}
	if refused != nil {
		return nil, false, refused
	}
	return links, true, nil
}

// readDeltaUnionTarget reads one generation's live delta identity, status, and
// scope active generation pointer. Each read closes its cursor before the
// caller issues the next statement: the destructive-successor guard runs these
// reads on its commit transaction (#8750 window), one connection, where pgx
// refuses a statement while an earlier cursor is open ("conn busy").
func (s FactStore) readDeltaUnionTarget(ctx context.Context, scopeID, generationID string) (deltaUnionTarget, error) {
	rows, err := s.database.QueryContext(ctx, deltaUnionTargetQuery, scopeID, generationID)
	if err != nil {
		return deltaUnionTarget{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		isDelta, deltaIncremental bool
		baseline, unionBase       string
		status, activeGenID       string
	)
	if rows.Next() {
		if scanErr := rows.Scan(&isDelta, &baseline, &unionBase, &deltaIncremental, &status, &activeGenID); scanErr != nil {
			return deltaUnionTarget{}, fmt.Errorf("resolve delta union target scan: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		return deltaUnionTarget{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	return deltaUnionTarget{
		isDelta:            isDelta,
		deltaIncremental:   deltaIncremental,
		commits:            deltaUnionCommitsFor(baseline, unionBase),
		status:             strings.TrimSpace(status),
		activeGenerationID: strings.TrimSpace(activeGenID),
	}, nil
}

// listFactsUnionChain loads and sequentially folds a verified delta chain
// [F, D1, ..., Dk] over its root base full generation F using
// facts.OverlayDeltaChain. Every prior link [F, D1, ..., D(k-1)] must return
// at least one fact row; an empty link fails closed with DeltaBaseMissingError.
func (s FactStore) listFactsUnionChain(
	ctx context.Context,
	scopeID string,
	generationID string,
	chain []deltaChainLink,
	commits deltaUnionCommits,
	delta []facts.Envelope,
	successOutcome projector.DeltaUnionOutcome,
) ([]facts.Envelope, projector.DeltaUnionOutcome, error) {
	if len(chain) < 2 {
		s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
		return nil, "", deltaBaseMissing(scopeID, generationID, commits)
	}
	if successOutcome == "" {
		successOutcome = projector.DeltaUnionBaseFound
	}
	base, err := s.listFactsGeneration(ctx, scopeID, chain[0].generationID)
	if err != nil {
		return nil, "", err
	}
	if len(base) == 0 {
		// The base row exists but carries no facts: retention drained it
		// without an event this probe could see, or its facts never
		// persisted. A stored full generation always carries at least its
		// repository fact, so an empty read is a pruned base.
		s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
		return nil, "", deltaBaseMissing(scopeID, generationID, commits)
	}

	priorFactCount := len(base)
	deltaLayers := make([][]facts.Envelope, 0, len(chain)-1)
	allDeltaScopesValid := true
	for _, mid := range chain[1 : len(chain)-1] {
		midFacts, err := s.listFactsGeneration(ctx, scopeID, mid.generationID)
		if err != nil {
			return nil, "", err
		}
		if len(midFacts) == 0 {
			s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, len(delta))
			return nil, "", deltaBaseMissing(scopeID, generationID, commits)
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
		// The store resolved a union but a delta link carries no
		// delta_generation repository fact, so the overlay falls back to
		// additive concatenation for gate/replay readers while the projector
		// refuses DeltaUnionScopeMismatch before any write (#8779).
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

// listFactsGeneration lives in generation_fetch.go: the keyset-chunked
// generation fetch (#11432), one read-only repeatable-read transaction per
// call with a per-page statement timeout.

// recordDeltaUnion counts one union or fast-path decision, records its fact
// counts, adds a span event to the active projection span, and logs one line.
// The span event and log carry both commits and whether the delta is chained
// (#8780); commit SHAs and chained never become metric labels. Nil instruments
// skip the metrics; a span without a recorder drops the event; a nil logger
// skips the log.
func (s FactStore) recordDeltaUnion(
	ctx context.Context,
	scopeID string,
	generationID string,
	commits deltaUnionCommits,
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
		attribute.Bool("chained", commits.chained()),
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
		slog.Bool("chained", commits.chained()),
	)
}

// recordDeltaUnionRefused records a refused union decision: the load failed
// closed before reading any base facts, so all counts are zero except the
// delta rows already read.
func (s FactStore) recordDeltaUnionRefused(
	ctx context.Context,
	scopeID string,
	generationID string,
	commits deltaUnionCommits,
	deltaCount int,
) {
	s.recordDeltaUnion(ctx, scopeID, generationID, commits,
		projector.DeltaUnionBaseMissingRefused, 0, deltaCount, 0)
}
