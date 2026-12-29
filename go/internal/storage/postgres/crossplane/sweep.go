// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	crossplanepath "github.com/eshu-hq/eshu/go/internal/contract/crossplane/chain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel/metric"

	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	crossplaneRedriveDefaultPageSize     = 500
	crossplaneRedriveDefaultLeaseTimeout = 10 * time.Minute
	// crossplaneRedriveDefaultCatchUpBatchSize bounds how many stale claims
	// one catch-up pass reclaims, keeping each pass's own work bounded (issue
	// #5476 P1-a).
	crossplaneRedriveDefaultCatchUpBatchSize = 50
)

// listActiveCrossplaneXRDsInGenerationQuery loads every active CrossplaneXRD
// content_entity fact for EXACTLY one XRD scope generation, fenced to that
// scope's CURRENT active_generation_id. An empty result means either the
// generation never carried an XRD, or (the design's fence (a)) the generation
// has since been superseded by a newer one -- both cases are a correct
// no-op for the caller, never an error.
const listActiveCrossplaneXRDsInGenerationQuery = `
SELECT fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND (fact.payload->>'entity_type' = 'CrossplaneXRD' OR fact.payload->>'entity_kind' = 'CrossplaneXRD')
`

const isCrossplaneXRDGenerationStillActiveQuery = `
SELECT EXISTS(
    SELECT 1 FROM ingestion_scopes WHERE scope_id = $1 AND active_generation_id = $2
)
`

// crossplaneRedriveXRDJoinKey is one (group, kind) identity one XRD in the
// source generation resolves K8sResource candidates against: kind is the
// XRD's claim kind (a Claim) or its composite kind (a direct XR, issue
// #12641). Mirrors reducer.crossplaneXRDJoinKey.
type crossplaneRedriveXRDJoinKey struct {
	group string
	kind  string
}

// crossplaneRedriveXRDCompositeKey is one (group, composite_kind, xrd_uid)
// identity used by the Composition redrive leg. Populated exclusively from
// spec.names.kind (never claim_kind) when entity_id is non-empty.
type crossplaneRedriveXRDCompositeKey struct {
	group         string
	compositeKind string
	xrdUID        string
}

type crossplaneRedriveXRDKeys struct {
	claimKeys     []crossplaneRedriveXRDJoinKey
	compositeKeys []crossplaneRedriveXRDCompositeKey
}

func (k crossplaneRedriveXRDKeys) empty() bool {
	return len(k.claimKeys) == 0 && len(k.compositeKeys) == 0
}

// CrossplaneRedriveSweepResult reports one Sweep call's outcome. Attempted is
// false when the sweep never started real work (no active XRD in the
// generation, or the row was already claimed/completed by another owner).
type CrossplaneRedriveSweepResult struct {
	Attempted bool
	// TargetsEnqueued counts the distinct target scopes scheduled by every
	// discovery leg; PagesProcessed counts every leg's pages.
	TargetsEnqueued int
	PagesProcessed  int
	// DeltaBaseTargetsEnqueued and DeltaBasePagesProcessed are the part of
	// TargetsEnqueued and PagesProcessed the delta-base leg contributed
	// (#10094). A target both legs reach counts once, for the active leg.
	DeltaBaseTargetsEnqueued int
	DeltaBasePagesProcessed  int
	// CompositionTargetsEnqueued and CompositionPagesProcessed are the part of
	// TargetsEnqueued and PagesProcessed the composition leg contributed. A
	// target already reached by an earlier leg counts once, for that leg.
	CompositionTargetsEnqueued int
	CompositionPagesProcessed  int
	// Outcome is a small fixed vocabulary suitable for a low-cardinality
	// telemetry label: no_active_xrd, already_in_progress, completed,
	// reclaimed_mid_sweep, sweep_error.
	Outcome string
}

const (
	crossplaneRedriveOutcomeNoActiveXRD       = "no_active_xrd"
	crossplaneRedriveOutcomeAlreadyInProgress = "already_in_progress"
	crossplaneRedriveOutcomeCompleted         = "completed"
	crossplaneRedriveOutcomeReclaimedMidSweep = "reclaimed_mid_sweep"
)

// CrossplaneRedriveIntentReplayer durably schedules one target Claim scope's
// SATISFIED_BY materialization on its stable queue item. A succeeded item
// reopens; a claimed or running item retains its lease and records replay
// debt; a missing item is enqueued. True means scheduling succeeded, not that
// an edge was written. False means a terminal or missing item could not be
// scheduled, so the caller must leave the sweep incomplete for recovery.
// ReducerQueue implements this via ReplayCrossplaneSatisfiedByMaterialization.
type CrossplaneRedriveIntentReplayer interface {
	ReplayCrossplaneSatisfiedByMaterialization(ctx context.Context, targetScopeID, targetGenerationID string) (bool, error)
}

// CrossplaneSatisfiedByRedriveSweeper runs the durable, bounded, paged
// cross-scope Claim re-drive sweep for one XRD source-generation (issue
// #5476). It is deliberately NOT run inside the projector Ack transaction:
// each target's replay request is persisted independently, so a crash or
// transient error mid-sweep leaves the claim for catch-up recovery.
//
// A live-trigger Sweep call that errors or whose process crashes mid-fan-out
// leaves crossplane_satisfied_by_redrive_state 'claimed' with an expiring
// lease. That row is only ever revisited by ANOTHER Sweep/SweepBatch attempt
// for the SAME (xrd_scope_id, xrd_generation_id) -- nothing re-triggers one
// automatically. SweepBatch is that recovery path: a periodic/startup
// catch-up caller (see cmd/projector's runCrossplaneRedriveCatchUpLoop) must
// invoke it regularly so a stuck claim is reclaimed once its lease expires
// and the remaining targets are re-driven, closing the exact unbounded
// false-negative window #5476 was filed to fix -- now via crash/error
// instead of ingestion order.
type CrossplaneSatisfiedByRedriveSweeper struct {
	// DB reads the XRD's own active generation state and the cross-scope
	// target-discovery pages.
	DB db.Queryer
	// State tracks durable claim/completion for the XRD generation being swept.
	State CrossplaneRedriveStateStore
	// Replayer durably schedules each target scope's SATISFIED_BY intent.
	Replayer CrossplaneRedriveIntentReplayer
	// DeltaBase discovers targets whose matching claim lives only in the
	// base full generation of a delta-active scope (#10094). Nil keeps the
	// active leg only, which misses those scopes.
	DeltaBase CrossplaneRedriveDeltaBaseTargetLister
	// Owner identifies this process class for the claim lease (mirrors
	// ProjectorQueue/ReducerQueue's LeaseOwner). NOT used as a completion
	// fence -- MarkCompleted fences on the bumped claim_fencing_token instead,
	// since Owner is commonly a static string shared by every replica and the
	// catch-up scanner (see migration 076's doc comment).
	Owner string
	// LeaseDuration bounds how long a claimed sweep may run before another
	// invocation may reclaim it. Zero defaults to 10 minutes.
	LeaseDuration time.Duration
	// PageSize bounds the target-discovery query's keyset page size. Zero
	// defaults to 500.
	PageSize int
	// Instruments records low-cardinality sweep telemetry. Nil is safe (no-op).
	Instruments *telemetry.Instruments
}

func (s CrossplaneSatisfiedByRedriveSweeper) pageSize() int {
	if s.PageSize > 0 {
		return s.PageSize
	}
	return crossplaneRedriveDefaultPageSize
}

func (s CrossplaneSatisfiedByRedriveSweeper) leaseDuration() time.Duration {
	if s.LeaseDuration > 0 {
		return s.LeaseDuration
	}
	return crossplaneRedriveDefaultLeaseTimeout
}

func (s CrossplaneSatisfiedByRedriveSweeper) validate() error {
	if s.DB == nil {
		return errors.New("crossplane redrive sweeper database is required")
	}
	if s.Replayer == nil {
		return errors.New("crossplane redrive sweeper replayer is required")
	}
	return nil
}

// Sweep runs the cross-scope Claim re-drive fan-out for one XRD source
// generation. It is safe to call redundantly (from the live post-activation
// trigger and a startup/periodic catch-up scan both firing for the same
// generation): EnsureQueued/ClaimExact converge to exactly one active sweeper
// at a time via FOR UPDATE SKIP LOCKED, and a generation already recorded
// 'completed' returns a no-op on the very first claim attempt.
//
// EnsureQueued+ClaimExact run BEFORE loadActiveXRDJoinKeys, not after (issue
// #5476 P1-a): the XRD lookup is a plain SELECT with no durable side effect,
// so a transient error there -- after Ack has already activated this exact
// generation -- used to leave NO crossplane_satisfied_by_redrive_state row at
// all. Since ClaimBatch's catch-up path (SweepBatch) only ever reclaims an
// EXISTING row, a rowless failure here was permanently unreachable by that
// recovery path, reopening the unbounded false-negative window #5476 exists
// to close, now via a lookup blip instead of ingestion order. Claiming first
// means the row is durably 'claimed' with an expiring lease before the lookup
// even runs, so a lookup failure always leaves a reclaimable marker.
func (s CrossplaneSatisfiedByRedriveSweeper) Sweep(
	ctx context.Context,
	xrdScopeID string,
	xrdGenerationID string,
) (CrossplaneRedriveSweepResult, error) {
	if err := s.validate(); err != nil {
		return CrossplaneRedriveSweepResult{}, err
	}
	if xrdScopeID == "" || xrdGenerationID == "" {
		return CrossplaneRedriveSweepResult{}, errors.New("crossplane redrive sweep requires xrd scope id and generation id")
	}

	if err := s.State.EnsureQueued(ctx, xrdScopeID, xrdGenerationID); err != nil {
		return CrossplaneRedriveSweepResult{}, err
	}
	claimed, fencingToken, err := s.State.ClaimExact(ctx, xrdScopeID, xrdGenerationID, s.Owner, s.leaseDuration())
	if err != nil {
		return CrossplaneRedriveSweepResult{}, err
	}
	if !claimed {
		// Already claimed by a live owner, or already completed.
		s.recordSweep(ctx, crossplaneRedriveOutcomeAlreadyInProgress)
		return CrossplaneRedriveSweepResult{Outcome: crossplaneRedriveOutcomeAlreadyInProgress}, nil
	}

	// Only now, with the row durably claimed under fencingToken, attempt the
	// XRD lookup. A transient error here (e.g. a connection blip) leaves the
	// row 'claimed' with an expiring lease -- SweepBatch reclaims and retries
	// this exact generation once the lease lapses (see doc comment above).
	keys, err := s.loadActiveXRDJoinKeys(ctx, xrdScopeID, xrdGenerationID)
	if err != nil {
		return CrossplaneRedriveSweepResult{}, err
	}
	if keys.empty() {
		// No active XRD in this exact generation (never had one, or already
		// superseded -- fence (a)). Resolve the already-claimed row to
		// completed immediately rather than leaving it claimed until the
		// lease expires: there is no fan-out to run, so completing now is
		// equivalent to, but faster than, letting a later reclaim discover
		// the same empty result.
		completed, completeErr := s.State.MarkCompleted(ctx, xrdScopeID, xrdGenerationID, fencingToken)
		if completeErr != nil {
			return CrossplaneRedriveSweepResult{}, completeErr
		}
		outcome := crossplaneRedriveOutcomeNoActiveXRD
		if !completed {
			// This invocation's lease expired mid-lookup and another
			// invocation reclaimed the row (bumping the fencing token); no
			// fan-out work was done here, so there is nothing to lose.
			outcome = crossplaneRedriveOutcomeReclaimedMidSweep
		}
		s.recordSweep(ctx, outcome)
		return CrossplaneRedriveSweepResult{Outcome: outcome}, nil
	}

	return s.runClaimedFanOut(ctx, xrdScopeID, xrdGenerationID, fencingToken, keys)
}

// sweepJoinKey pages one discovery leg's target scopes for one XRD (group,
// kind) join key, with its own keyset cursor, and durably schedules
// each newly seen target once. seenTargets deduplicates scopes across legs
// and join keys in this generation. superseded reports the
// active-generation fence firing mid-sweep, so the caller stops processing
// further legs and join keys.
//
// ReplayCrossplaneSatisfiedByMaterialization uses the stable queue item's
// atomic replay UPDATE: succeeded work reopens, while claimed or running
// work keeps its lease and carries replay debt. A missing item is enqueued;
// a concurrent insert winner receives a fresh replay UPDATE. If a terminal
// or missing item remains unscheduled, replay reports false. False is an
// error here, leaving the sweep claimed for catch-up or operator repair
// instead of completing with a silently lost replay.
//
// Scheduling does not wait for or establish successful handler or edge
// completion. This function must never write the target
// ledger: an enqueued intent can later fail or dead-letter without committing
// an edge. CrossplaneSatisfiedByMaterializationHandler.recordRedriveLedger
// owns that write, strictly after confirmed edge materialization. Repeated
// scheduling uses the same per-scope EntityKey and cannot create a second
// stable work item.
func (s CrossplaneSatisfiedByRedriveSweeper) sweepJoinKey(
	ctx context.Context,
	xrdScopeID string,
	xrdGenerationID string,
	key crossplaneRedriveXRDJoinKey,
	leg crossplaneRedriveLeg,
	seenTargets map[string]struct{},
	result *CrossplaneRedriveSweepResult,
) (bool, error) {
	page := CrossplaneRedriveTargetPage{
		Group: key.group, ClaimKind: key.kind, XRDScopeID: xrdScopeID, Limit: s.pageSize(),
	}
	for {
		stillActive, err := s.isXRDGenerationStillActive(ctx, xrdScopeID, xrdGenerationID)
		if err != nil {
			return false, err
		}
		if !stillActive {
			// Fence (a): the XRD generation was superseded mid-sweep. Stop
			// without resurrecting stale intents; the new generation's own
			// activation enqueues its own fresh sweep.
			return true, nil
		}

		// Fully drain and close the page's rows BEFORE issuing any write
		// (ReplayCrossplaneSatisfiedByMaterialization). s.DB and s.Replayer
		// commonly share one underlying connection pool in production
		// (cmd/projector wires both from the same *sql.DB); calling a write
		// while this SELECT's rows are still open would hold this page's
		// connection checked out and try to acquire a second one for the
		// write from the same pool -- a self-inflicted pool-exhaustion
		// deadlock under a small pool, and needless connection pressure even
		// under a larger one.
		targets, err := leg.fetch(ctx, page)
		if err != nil {
			return false, err
		}

		last := page.AfterScopeID
		for _, target := range targets {
			last = target.ScopeID
			if _, seen := seenTargets[target.ScopeID]; seen {
				continue
			}
			scheduled, err := s.Replayer.ReplayCrossplaneSatisfiedByMaterialization(ctx, target.ScopeID, target.GenerationID)
			if err != nil {
				return false, fmt.Errorf("replay crossplane satisfied-by materialization for %q: %w", target.ScopeID, err)
			}
			if !scheduled {
				return false, fmt.Errorf("replay crossplane satisfied-by materialization for %q: stable work item is not schedulable", target.ScopeID)
			}
			seenTargets[target.ScopeID] = struct{}{}
			switch leg.read {
			case crossplaneRedriveReadDeltaBase:
				result.DeltaBaseTargetsEnqueued++
			case crossplaneRedriveReadComposition:
				result.CompositionTargetsEnqueued++
			}
		}
		result.PagesProcessed++
		switch leg.read {
		case crossplaneRedriveReadDeltaBase:
			result.DeltaBasePagesProcessed++
		case crossplaneRedriveReadComposition:
			result.CompositionPagesProcessed++
		}

		if len(targets) < page.Limit {
			return false, nil
		}
		page.AfterScopeID = last
	}
}

func (s CrossplaneSatisfiedByRedriveSweeper) isXRDGenerationStillActive(
	ctx context.Context,
	xrdScopeID string,
	xrdGenerationID string,
) (bool, error) {
	rows, err := s.DB.QueryContext(ctx, isCrossplaneXRDGenerationStillActiveQuery, xrdScopeID, xrdGenerationID)
	if err != nil {
		return false, fmt.Errorf("check crossplane xrd generation still active: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("check crossplane xrd generation still active: %w", err)
		}
		return false, nil
	}
	var stillActive bool
	if err := rows.Scan(&stillActive); err != nil {
		return false, fmt.Errorf("scan crossplane xrd generation still active: %w", err)
	}
	return stillActive, nil
}

// loadActiveXRDJoinKeys loads every distinct (group, kind) join key among the
// XRD generation's active CrossplaneXRD facts: one per non-empty claim kind
// and one per non-empty composite kind (issue #12641), so a target scope
// whose direct XR projected before the XRD is re-driven too. An empty result
// means the generation carries no active XRD (never had one, or -- fence (a)
// -- has since been superseded), which the caller treats as a no-op.
func (s CrossplaneSatisfiedByRedriveSweeper) loadActiveXRDJoinKeys(
	ctx context.Context,
	xrdScopeID string,
	xrdGenerationID string,
) (crossplaneRedriveXRDKeys, error) {
	rows, err := s.DB.QueryContext(ctx, listActiveCrossplaneXRDsInGenerationQuery, xrdScopeID, xrdGenerationID)
	if err != nil {
		return crossplaneRedriveXRDKeys{}, fmt.Errorf("list active crossplane xrds in generation: %w", err)
	}
	defer func() { _ = rows.Close() }()

	seenClaims := make(map[crossplaneRedriveXRDJoinKey]struct{})
	seenComposites := make(map[crossplaneRedriveXRDCompositeKey]struct{})
	var out crossplaneRedriveXRDKeys
	for rows.Next() {
		var raw []byte
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return crossplaneRedriveXRDKeys{}, fmt.Errorf("scan active crossplane xrd: %w", scanErr)
		}
		payload, jsonErr := payloadstore.UnmarshalFactPayload(raw)
		if jsonErr != nil {
			continue
		}
		entityID, relPath := crossplaneRedriveXRDMeta(raw)
		if crossplanepath.IsExcludedPath(relPath) {
			continue
		}
		group, kind, claimKind := crossplaneRedriveXRDFields(payload)
		if group == "" {
			continue
		}
		for _, candidateKind := range [...]string{claimKind, kind} {
			if candidateKind == "" {
				continue
			}
			key := crossplaneRedriveXRDJoinKey{group: group, kind: candidateKind}
			if _, dup := seenClaims[key]; dup {
				continue
			}
			seenClaims[key] = struct{}{}
			out.claimKeys = append(out.claimKeys, key)
		}
		if kind != "" && entityID != "" {
			compKey := crossplaneRedriveXRDCompositeKey{
				group:         group,
				compositeKind: kind,
				xrdUID:        entityID,
			}
			if _, dup := seenComposites[compKey]; !dup {
				seenComposites[compKey] = struct{}{}
				out.compositeKeys = append(out.compositeKeys, compKey)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return crossplaneRedriveXRDKeys{}, fmt.Errorf("list active crossplane xrds in generation: %w", err)
	}
	return out, nil
}

// crossplaneRedriveXRDFields reads (spec.group, spec.names.kind,
// spec.claimNames.kind) from a CrossplaneXRD content_entity payload. Mirrors
// reducer.crossplaneXRDCandidateFromPayload's field paths exactly (nested
// under entity_metadata, per
// internal/collector/git/content/envelopes.go's gitcontent.ContentEntityFactEnvelope);
// duplicated locally rather than imported because the reducer package's
// helpers are unexported and this package must not reach into reducer
// internals. Keep both in sync if the parser's payload shape changes.
func crossplaneRedriveXRDFields(payload map[string]any) (group, kind, claimKind string) {
	metadata, ok := payload["entity_metadata"].(map[string]any)
	if !ok {
		return "", "", ""
	}
	group, _ = metadata["group"].(string)
	kind, _ = metadata["kind"].(string)
	claimKind, _ = metadata["claim_kind"].(string)
	return group, kind, claimKind
}

func crossplaneRedriveXRDMeta(raw []byte) (entityID, relPath string) {
	var meta struct {
		EntityID     string `json:"entity_id"`
		RelativePath string `json:"relative_path"`
		Path         string `json:"path"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return "", ""
	}
	if meta.RelativePath != "" {
		return meta.EntityID, meta.RelativePath
	}
	return meta.EntityID, meta.Path
}

func (s CrossplaneSatisfiedByRedriveSweeper) recordSweep(ctx context.Context, outcome string) {
	if s.Instruments == nil || s.Instruments.CrossplaneRedriveSweeps == nil {
		return
	}
	s.Instruments.CrossplaneRedriveSweeps.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrOutcome(outcome),
	))
}
