// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	awscarry "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const successorGuardAnchorFilePathsQuery = `
SELECT COALESCE(payload ->> 'relative_path', '')
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = 'file'
`

// guardPriorSide is one generation sized for the guard's prior: the
// duplicate-check candidate or the scope's active generation (#8750 F1).
type guardPriorSide struct {
	id    string
	sized bool
	// counts are the generation's guard counts: the base+own union for a
	// delta with a base, own rows otherwise.
	counts pgshared.GuardFactCounts
	// orphan (#8362): a delta whose base is missing, sized on its own rows.
	orphan bool
	// unioned reports that counts are not the generation's own file rows,
	// so they cannot stand in for an anchor's file count.
	unioned bool
}

// collector is the side's collector row count for the guard log, -1 when
// the side was not sized.
func (side guardPriorSide) collector() int {
	if !side.sized {
		return -1
	}
	return side.counts.Collector
}

// SuccessorPrior carries the candidate past the duplicate check so the
// guard compares without re-reading. counts are the larger of the candidate
// and the active generation (pickGuardPrior); a full successor is compared
// with counts.Collector. orphanFallback (#8362): the deciding side holds
// only a base-missing delta's own rows; an empty successor still refuses.
// For a delta successor the anchor fields name the base full generation the
// projector will overlay it on (#8750). activeRead, hasActive, and activeID
// record the active read as it ran, so the in-tx recheck compares it exactly
// (#8750 window).
type SuccessorPrior struct {
	candidate backfill.UnchangedGenerationCandidate
	found     bool
	// priorLive: a prior generation is pending or active (#10037).
	priorLive            bool
	counts               pgshared.GuardFactCounts
	orphanFallback       bool
	fromActive           bool
	sizingID             string
	candidateSide        guardPriorSide
	activeSide           guardPriorSide
	AnchorID             string
	AnchorIDs            []string
	AnchorEffectivePaths []string
	AnchorMissing        bool
	AnchorFiles          int
	activeRead           bool
	HasActive            bool
	ActiveID             string
}

// sizing names how counts was derived, for the guard log.
func (p SuccessorPrior) sizing() string {
	switch {
	case p.orphanFallback:
		return "own_rows_base_missing"
	case p.fromActive:
		return "active"
	default:
		return "candidate"
	}
}

// hasUnionedSide reports whether either sized prior side is a delta prior
// (base+own union, or orphan own-rows fallback).
func (p SuccessorPrior) hasUnionedSide() bool {
	return (p.candidateSide.sized && p.candidateSide.unioned) ||
		(p.activeSide.sized && p.activeSide.unioned)
}

// pickGuardPrior chooses the guard's prior from the sized sides (#8750 F1
// ruling): the side with more collector rows decides, the candidate on a
// tie. An unsized side never decides. When both sides are empty the prior
// is orphan if either side is (#8362: an empty successor still refuses).
func pickGuardPrior(candidate, active guardPriorSide) (chosen guardPriorSide, fromActive bool) {
	if !active.sized {
		return candidate, false
	}
	if !candidate.sized || active.counts.Collector > candidate.counts.Collector {
		return active, true
	}
	if candidate.counts.Collector <= 0 && active.orphan {
		candidate.orphan = true
	}
	return candidate, false
}

// SuccessorPriorForGuard reads the guard counts on database: the base
// connection before the commit transaction opens, and the commit transaction
// when the in-tx recheck re-sizes (#8750 window). The prior is the larger of the
// duplicate-check candidate and the scope's active generation (#8750 F1): a
// pending candidate is not yet in the graph, and the claim sweep lets a
// newer full supersede it unprojected, so neither side alone bounds what a
// successor retracts. A pending candidate counts only while its projector
// work is live; a wedged one cannot activate, so next to an active
// generation it is not sized. An active candidate is the active generation:
// no extra read. Every read failure fails closed. For a delta successor it
// also resolves the anchor — the newest projected full generation at the
// delta's baseline commit, through the projector's own resolver — and the
// anchor's file count.
func (s IngestionStore) SuccessorPriorForGuard(
	ctx context.Context,
	database db.ExecQueryer,
	scopeValue scope.IngestionScope,
	candidate backfill.UnchangedGenerationCandidate,
	found bool,
	generation scope.ScopeGeneration,
) (SuccessorPrior, error) {
	prior := SuccessorPrior{candidate: candidate, found: found}
	// The write-once arm reads only priorLive, settled here before any
	// sizing early return; the in-tx recheck re-reads it (#8750 window).
	prior.priorLive = found && (candidate.Status == scope.GenerationStatusPending || candidate.Status == scope.GenerationStatusActive)
	if !found || (generation.TrustedDeletion && !generation.WriteOnce) {
		return prior, nil
	}
	if candidate.Status != scope.GenerationStatusActive {
		activeID, hasActive, err := activeGenerationForGuard(ctx, database, scopeValue.ScopeID)
		if err != nil {
			return SuccessorPrior{}, fmt.Errorf("read active generation for successor guard on scope %s: %w", scopeValue.ScopeID, err)
		}
		prior.activeRead, prior.HasActive, prior.ActiveID = true, hasActive, activeID
		prior.priorLive = prior.priorLive || hasActive
		if hasActive && activeID != candidate.GenerationID {
			if prior.activeSide, err = s.sizeGuardGeneration(ctx, database, scopeValue, generation, candidate.GenerationID, activeID); err != nil {
				return SuccessorPrior{}, err
			}
		}
	}
	if candidate.WorkLive || !prior.activeSide.sized {
		var err error
		if prior.candidateSide, err = s.sizeGuardGeneration(ctx, database, scopeValue, generation, candidate.GenerationID, candidate.GenerationID); err != nil {
			return SuccessorPrior{}, err
		}
	}
	chosen, fromActive := pickGuardPrior(prior.candidateSide, prior.activeSide)
	prior.counts, prior.orphanFallback, prior.fromActive, prior.sizingID = chosen.counts, chosen.orphan, fromActive, chosen.id
	if !generation.IsDelta {
		return prior, nil
	}
	// Resolve the anchor full generation: fenced deltas look up by union-base
	// commit; unfenced incremental filesystem deltas (both commits empty)
	// resolve the newest prior activated full generation (#R-F4).
	commits := deltachain.CommitsFor(generation.DeltaBaselineCommitSHA, generation.DeltaUnionBaseCommitSHA)
	var (
		anchorID string
		err      error
	)
	if commits.Baseline == "" && commits.UnionBase == "" {
		anchorID, err = deltachain.ResolveUnfencedAnchor(ctx, database, scopeValue.ScopeID, generation.GenerationID)
	} else {
		anchorID, err = pgshared.ResolveDeltaBaseAtCommit(ctx, database, s.Logger, scopeValue.ScopeID, generation.GenerationID, commits)
	}
	if err != nil {
		if isDeltaBaseMissing(err) {
			prior.AnchorMissing = true
			return prior, nil
		}
		return SuccessorPrior{}, fmt.Errorf("resolve delta successor anchor for scope %s: %w", scopeValue.ScopeID, err)
	}
	prior.AnchorID = anchorID
	prior.AnchorIDs = []string{anchorID}
	// If the currently active generation is an incremental delta chain rooted
	// at anchorID, compute the exact effective live file set of
	// [F, D1, ..., D(k-1)] so both input.AnchorFiles and touched-file counting
	// operate over the same set (accounting for intermediate adds/deletes).
	activeChainGenID := ""
	switch {
	case prior.candidate.Status == scope.GenerationStatusActive && prior.candidate.GenerationID != "" && prior.candidate.GenerationID != anchorID:
		activeChainGenID = prior.candidate.GenerationID
	case prior.HasActive && prior.ActiveID != "" && prior.ActiveID != anchorID:
		activeChainGenID = prior.ActiveID
	}
	if activeChainGenID != "" {
		if activeChain, activeTarget, want, chainErr := pgshared.ResolveDeltaUnionChain(ctx, database, s.Logger, scopeValue.ScopeID, activeChainGenID); chainErr == nil &&
			want && activeTarget.DeltaIncremental && len(activeChain) >= 2 && activeChain[0].GenerationID == anchorID {
			ids := make([]string, 0, len(activeChain))
			for _, link := range activeChain {
				ids = append(ids, link.GenerationID)
			}
			prior.AnchorIDs = ids
		}
	}
	if len(prior.AnchorIDs) > 1 {
		effectivePaths, effErr := deltachain.EffectiveLiveFilePaths(ctx, database, scopeValue.ScopeID, prior.AnchorIDs)
		if effErr != nil {
			return SuccessorPrior{}, fmt.Errorf("read delta successor anchor chain files for scope %s: %w", scopeValue.ScopeID, effErr)
		}
		prior.AnchorEffectivePaths = effectivePaths
		prior.AnchorFiles = len(effectivePaths)
		return prior, nil
	}
	for _, side := range []guardPriorSide{prior.candidateSide, prior.activeSide} {
		if side.sized && side.id == anchorID && !side.unioned {
			prior.AnchorFiles = side.counts.Files
			return prior, nil
		}
	}
	anchorCounts, err := pgshared.CountGuardFactsGeneration(ctx, database, scopeValue.ScopeID, anchorID)
	if err != nil {
		return SuccessorPrior{}, fmt.Errorf("count delta successor anchor facts for scope %s: %w", scopeValue.ScopeID, err)
	}
	prior.AnchorFiles = anchorCounts.Files
	return prior, nil
}

// sizeGuardGeneration sizes one prior generation, candidate or active, so
// the two sides cannot drift: a delta with a base reports its union, a delta
// whose base is missing (#8362) falls back to its own rows and logs the
// successor_prior_orphan_fallback stage (candidate_generation_id stays the
// duplicate-check candidate; prior_sizing_generation_id names the generation
// sized), and any other failure (the
// fallback's included) fails closed.
func (s IngestionStore) sizeGuardGeneration(
	ctx context.Context,
	database db.ExecQueryer,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	candidateID string,
	generationID string,
) (guardPriorSide, error) {
	counts, unioned, err := pgshared.CountGuardFacts(ctx, database, s.Logger, scopeValue.ScopeID, generationID)
	if err == nil {
		return guardPriorSide{id: generationID, sized: true, counts: counts, unioned: unioned}, nil
	}
	if !isDeltaBaseMissing(err) {
		return guardPriorSide{}, fmt.Errorf("count prior generation facts for scope %s generation %s: %w", scopeValue.ScopeID, generationID, err)
	}
	// The prior is a delta with no base full generation: the union size is
	// unknowable, so size it on its own fact_records rows instead.
	fallback, err := pgshared.CountGuardFactsGeneration(ctx, database, scopeValue.ScopeID, generationID)
	if err != nil {
		return guardPriorSide{}, fmt.Errorf("count prior generation facts fallback for scope %s generation %s: %w", scopeValue.ScopeID, generationID, err)
	}
	s.logCommitStage(ctx, scopeValue, generation, "successor_prior_orphan_fallback", time.Now(),
		slog.String("candidate_generation_id", candidateID),
		slog.String("prior_sizing_generation_id", generationID),
		slog.Int("prior_fact_count_fallback", fallback.Collector))
	return guardPriorSide{id: generationID, sized: true, counts: fallback, orphan: true, unioned: true}, nil
}

func isDeltaBaseMissing(err error) bool {
	var baseMissing *projector.DeltaBaseMissingError
	return errors.As(err, &baseMissing)
}

// SuccessorObserver collects, while the fact stream lands, what the guard
// needs to size a delta successor: its delta_generation repository fact and
// the relative paths of its live file facts. It costs one map lookup per
// envelope and keeps file paths only for delta generations.
type SuccessorObserver struct {
	keepFiles              bool
	Scope                  facts.DeltaScope
	liveRelativePaths      []string
	tombstoneRelativePaths []string
	nonCarried             *awscarry.NonCarriedFailureObserver
}

// NewSuccessorObserver constructs a SuccessorObserver for generation.
func NewSuccessorObserver(generation scope.ScopeGeneration) *SuccessorObserver {
	return &SuccessorObserver{keepFiles: generation.IsDelta}
}

// Observe records one streamed envelope. The repository check is a cheap
// prefix filter; facts.ParseDeltaScope applies the overlay's own kind
// normalization (it accepts the legacy "repositoryFact" kind).
func (o *SuccessorObserver) Observe(envelope facts.Envelope) {
	if o.nonCarried != nil {
		o.nonCarried.ObserveEnvelope(factenvelope.FactSchemaFromInternal(envelope))
	}
	if !o.Scope.IsDelta && strings.HasPrefix(envelope.FactKind, "repository") {
		if parsed := facts.ParseDeltaScope([]facts.Envelope{envelope}); parsed.IsDelta {
			o.Scope = parsed
		}
		return
	}
	if !o.keepFiles {
		return
	}
	rel, ok := facts.FileFactRelativePath(envelope)
	if !ok {
		return
	}
	if envelope.IsTombstone {
		o.tombstoneRelativePaths = append(o.tombstoneRelativePaths, rel)
		return
	}
	o.liveRelativePaths = append(o.liveRelativePaths, rel)
}

// UnionSets returns the qualified touched-or-live path set and the count of
// distinct qualified live file paths, matched exactly as OverlayDeltaBase
// matches base rows. A file tombstone joins the set even when the repository
// fact does not list its path (review F3): the overlay drops a base row by
// tombstone stable key too. That is exact when the keys match and stricter
// otherwise.
func (o *SuccessorObserver) UnionSets() (map[string]struct{}, int) {
	touchedOrLive := o.Scope.Touched()
	for _, rel := range o.tombstoneRelativePaths {
		if qualified := o.qualify(rel); qualified != "" {
			touchedOrLive[qualified] = struct{}{}
		}
	}
	live := make(map[string]struct{}, len(o.liveRelativePaths))
	for _, rel := range o.liveRelativePaths {
		qualified := o.qualify(rel)
		if qualified == "" {
			continue
		}
		live[qualified] = struct{}{}
		touchedOrLive[qualified] = struct{}{}
	}
	return touchedOrLive, len(live)
}

func (o *SuccessorObserver) qualify(rel string) string {
	return o.Scope.FilePath(facts.Envelope{FactKind: "file", Payload: map[string]any{"relative_path": rel}})
}

// refuseDestructiveSuccessor evaluates the #7926/#8750 destructive-successor
// backstop after the fact stream lands and before projector work is enqueued.
// Refusals roll the commit transaction back, record the skipped refresh and
// eshu_dp_ingestion_successor_guard_decisions_total, and report handled.
func (s IngestionStore) refuseDestructiveSuccessor(
	ctx context.Context,
	tx db.Transaction,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	prior SuccessorPrior,
	successorFacts int,
	observer *SuccessorObserver,
) (bool, error) {
	guardStart := time.Now()
	input := backfill.SuccessorGuardInput{
		PriorFound:                 prior.found,
		PriorCollector:             prior.counts.Collector,
		PriorOrphan:                prior.orphanFallback,
		SuccessorFacts:             successorFacts,
		TrustedDeletion:            generation.TrustedDeletion,
		WriteOnce:                  generation.WriteOnce,
		PriorLive:                  prior.priorLive,
		HasNonCarriedLoaderFailure: !prior.hasUnionedSide() && observer.nonCarried.HasFailedSlices(),
	}
	kind := telemetry.SuccessorGuardKindFull
	var touchedOrLive map[string]struct{}
	if generation.IsDelta {
		kind = telemetry.SuccessorGuardKindDelta
	}
	if generation.IsDelta != observer.Scope.IsDelta {
		// The generation and its stream disagree on whether it is a delta.
		// Without the touched paths the union is unknowable, so it is sized
		// as a full: the stricter rule.
		s.logCommitStage(ctx, scopeValue, generation, "successor_delta_scope_mismatch", guardStart,
			slog.Bool("generation_is_delta", generation.IsDelta),
			slog.Bool("stream_delta_generation", observer.Scope.IsDelta))
	} else if generation.IsDelta {
		input.Delta = true
		input.AnchorMissing = prior.AnchorMissing
		input.AnchorFiles = prior.AnchorFiles
		touchedOrLive, input.LiveFiles = observer.UnionSets()
		input.TouchedOrLive = len(touchedOrLive)
	}
	decision := backfill.DecideSuccessor(input)
	refuse := decision.Refuse
	unionFiles := -1
	var probeDuration time.Duration
	var nonCarriedOutcome carry.NonCarriedGuardOutcome
	if decision.NeedsProbe {
		probeStart := time.Now()
		var (
			touched int
			err     error
		)
		if prior.AnchorEffectivePaths != nil {
			touched = deltachain.CountEffectivePathsTouched(prior.AnchorEffectivePaths, observer.Scope, touchedOrLive)
		} else {
			touched, err = deltachain.CountAnchorFilesTouched(ctx, tx, successorGuardAnchorFilePathsQuery, scopeValue.ScopeID, prior.AnchorID, observer.Scope, touchedOrLive)
		}
		probeDuration = time.Since(probeStart)
		if err != nil {
			return false, err
		}
		refuse, unionFiles = backfill.DecideDeltaFileUnion(input.AnchorFiles, touched, input.LiveFiles)
	} else if decision.NeedsNonCarriedProbe {
		var err error
		nonCarriedOutcome, err = s.evaluateNonCarriedGuard(ctx, tx, scopeValue.ScopeID, prior, successorFacts, observer)
		if err != nil {
			return false, err
		}
		refuse = nonCarriedOutcome.Refuse
	}
	s.recordSuccessorGuardDecision(ctx, kind, decision.Rule, refuse)
	guardAttrs := []any{
		slog.String("successor_kind", kind),
		slog.String("rule", decision.Rule),
		slog.Bool("refused", refuse),
		slog.Int("prior_collector_fact_count", prior.counts.Collector),
		slog.Int("prior_reducer_fact_count", prior.counts.Total-prior.counts.Collector),
		slog.String("prior_sizing", prior.sizing()),
		slog.String("prior_sizing_generation_id", prior.sizingID),
		slog.Int("prior_active_collector_fact_count", prior.activeSide.collector()),
		slog.Int("prior_candidate_collector_fact_count", prior.candidateSide.collector()),
		slog.Int("successor_fact_count", successorFacts),
	}
	if input.Delta {
		guardAttrs = append(guardAttrs,
			slog.Int("anchor_file_count", input.AnchorFiles),
			slog.Int("touched_path_count", input.TouchedOrLive),
			slog.Int("manifest_path_count", len(observer.Scope.Touched())),
			slog.Int("successor_live_file_count", input.LiveFiles),
			slog.Int("union_file_lower_bound", decision.UnionLowerBound),
		)
	}
	if decision.NeedsProbe {
		guardAttrs = append(guardAttrs,
			slog.Int("union_file_count", unionFiles),
			slog.Float64("probe_duration_seconds", probeDuration.Seconds()),
		)
	}
	if decision.NeedsNonCarriedProbe {
		guardAttrs = append(guardAttrs, nonCarriedOutcome.LogAttrs()...)
	}
	s.logCommitStage(ctx, scopeValue, generation, "successor_guard", guardStart, guardAttrs...)
	if !refuse {
		return false, nil
	}
	if rollbackErr := tx.Rollback(); rollbackErr != nil {
		return false, fmt.Errorf("rollback destructive successor: %w", rollbackErr)
	}
	// A write-once refusal is benign (#10037): no skipped refresh, no
	// successor hold; the disposition still marks the claim refused.
	if decision.Rule != telemetry.SuccessorGuardRuleWriteOnce {
		s.BackfillStore().RecordSkippedRefresh(ctx, scopeValue, generation, prior.candidate.GenerationID,
			telemetry.RefreshSkipReasonDestructiveSuccessor)
	}
	collector.MarkCommitRefused(ctx, collector.CommitRefusal{
		Reason: telemetry.RefreshSkipReasonDestructiveSuccessor,
		Rule:   decision.Rule,
	})
	consecutive := 0
	if decision.Rule != telemetry.SuccessorGuardRuleWriteOnce {
		consecutive = s.recordSuccessorRefusal(ctx, scopeValue, generation)
	}
	s.logCommitStage(ctx, scopeValue, generation, "refuse_destructive_successor", guardStart,
		slog.Int("consecutive_refusals", consecutive),
		slog.String("candidate_generation_id", prior.candidate.GenerationID),
		slog.String("rule", decision.Rule),
		slog.Int("prior_fact_count", prior.counts.Collector),
		slog.Int("prior_reducer_fact_count", prior.counts.Total-prior.counts.Collector),
		slog.String("prior_sizing", prior.sizing()),
		slog.String("prior_sizing_generation_id", prior.sizingID),
		slog.Bool("prior_orphan_fallback", prior.orphanFallback),
		slog.Int("successor_fact_count", successorFacts),
	)
	return true, nil
}
