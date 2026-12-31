// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CatalogBaselineQuery reports whether any memo row exists (the
// baseline the catalog guard needs) and whether any memo row records a
// catalog fingerprint other than $1. Each arm reads the active partitions
// first and falls back to the owed scopes' own latest memo, any generation
// ($2, DISTINCT scope_ids): a quiet generation that advanced past its memo
// still proves catalog currency when its scope's latest memo carries the
// current fingerprint (#7638 item 9). The latest memo is the greatest
// committed_at (generation_id breaks ties). committed_at records a memo's
// first publication, in activation order, not observation recency: memos are
// written only for the scope's active generation under its lock, a superseded
// generation never becomes active again (#7130), so a newer generation's
// first memo commits after every memo of an older one. The whole pass does
// not re-stamp a partition it did not change (#8082), which keeps a memo at
// its first publication and keeps that order. If a future path ever writes
// memos for non-active generations, this ordering argument must be
// revisited.
const CatalogBaselineQuery = `WITH memo_latest_generations AS (
    SELECT
        scope.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM (
        SELECT DISTINCT scope_id
        FROM deferred_backfill_partition_memo
    ) AS memo_scopes
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = memo_scopes.scope_id
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
),
owed_latest_memo AS (
    SELECT DISTINCT ON (memo.scope_id)
        memo.scope_id,
        memo.catalog_fingerprint
    FROM deferred_backfill_partition_memo AS memo
    WHERE memo.scope_id = ANY($2)
    ORDER BY memo.scope_id, memo.committed_at DESC, memo.generation_id DESC
)
SELECT
    EXISTS (
        SELECT 1
        FROM deferred_backfill_partition_memo AS memo
        JOIN memo_latest_generations AS latest
          ON latest.scope_id = memo.scope_id
         AND latest.generation_id = memo.generation_id
    ) OR EXISTS (
        SELECT 1 FROM owed_latest_memo
    ),
    EXISTS (
        SELECT 1
        FROM deferred_backfill_partition_memo AS memo
        JOIN memo_latest_generations AS latest
          ON latest.scope_id = memo.scope_id
         AND latest.generation_id = memo.generation_id
        WHERE memo.catalog_fingerprint <> $1
    ) OR EXISTS (
        SELECT 1 FROM owed_latest_memo WHERE catalog_fingerprint <> $1
    )
`

// TargetedMaintenanceResult reports one partition-scoped pass.
type TargetedMaintenanceResult struct {
	// Outcomes holds one result per requested owed partition, in (scope_id,
	// generation_id) order. It is filled on refusal too, so a superseded or
	// inapplicable owed partition is never reported as refused.
	Outcomes []TargetedMaintenanceOutcome
	// Promoted are dependent partitions processed as owed because they had no
	// committed backward_evidence phase.
	Promoted []OwedPartition
	// Loaded are the partitions handed to the memo-gated fact loader.
	Loaded []OwedPartition
	// Affected are the partitions whose evidence was written, whose phase was
	// published, and whose dependents were reopened.
	Affected []OwedPartition
	// SnapshotConflicts are scopes whose generation advanced between the
	// closure reads; their repositories were skipped this pass.
	SnapshotConflicts []string
	// Parked are partitions whose fact load breached the fact-load budget
	// this pass (#11536), in (scope_id, generation_id) order. They
	// contributed no facts, published no phase, and wrote no memo row,
	// while their healthy closure siblings committed normally. When an
	// owed applicable partition is parked the pass also returns
	// ErrTargetedMaintenanceFactLoadBudgetExceeded so the consumer holds.
	Parked []OwedPartition
	// EvidenceFacts counts evidence facts handed to the batch writer.
	EvidenceFacts int
	// RemoteStateEvidenceFacts counts the terraform_remote_state evidence
	// facts among them (#12701).
	RemoteStateEvidenceFacts int
	// Published counts phase rows the fan-in published.
	Published int
	// InboundRows and InboundBytes count the anchor-scoped inbound facts the
	// closure loaded across all rounds (#9781), in rows and raw payload bytes.
	// They are recorded by the inbound metric so an operator reads the load the
	// inbound byte budget bounds, even when the pass fails on that budget.
	InboundRows  int64
	InboundBytes int64
	// Reopened counts reopened work items per reducer domain.
	Reopened map[string]int
	// SkipSetUnavailable is true when the memo gate failed and every
	// relationship-domain candidate was reopened.
	SkipSetUnavailable bool
	// OwedRecorded counts the partitions site A owed a reopen replay before
	// the memo publish (#11728 family 1b), each in both relationship
	// domains, and OwedSeconds is site A's wall time. Site B's partitions
	// (new evidence under a batch) are a subset of site A's on a pass that
	// reaches the publish. Both are recorded on a failed pass too.
	OwedRecorded int
	OwedSeconds  float64
}

// RunDeferredRelationshipMaintenanceForPartitions runs deferred relationship
// maintenance for the owed (scope_id, generation_id) partitions only. It is
// composed from the whole pass's own pieces so that, for every partition it
// touches, the committed relationship_evidence_facts rows, the
// graph_projection_phase_state and memo rows, and the reopened fact_work_items
// equal what RunDeferredRelationshipMaintenance produces for that partition:
//
//   - owed classification: a partition whose scope moved on is not_active; an
//     active partition with no repository in the shipped active-repository
//     read is inapplicable (no pass can publish its phase).
//   - catalog churn unblocked (Option 2A, #11942 Stage 2B): targeted
//     maintenance always runs its closure using the current repository catalog,
//     stamping deferred_backfill_partition_memo only for contributing affected
//     partitions and leaving untouched stale-fingerprint partitions for the
//     sharded backstop.
//   - affected set: resolveTargetedMaintenanceClosure, which adds inbound and
//     cross-scope sources found by backfill.LoadAnchorScopedRelationshipFacts.
//   - fact load, writes and publication: the whole pass's memo-gated loader,
//     batch writer (with a repo-bounded under-lock read derived from the
//     shipped query) and unchanged fan-in, all with instruments off so the
//     whole pass's eshu_dp_deferred_backfill_* series stay its own.
//   - reopen: reopenTargetedMaintenanceWorkItems over the exact affected
//     partitions. Correlation reopen is partition-scoped here: the fleet-wide
//     replay of the cross-scope correlation domains stays on the epoch whole
//     pass, and is not part of the activation obligation (#7584).
//
// Partitions outside the affected set are not written, published or reopened.
// Per-owed results are in TargetedMaintenanceResult.Outcomes; the returned
// error is a pass-level refusal (match with errors.Is) or an operational
// failure.
func (s Store) RunDeferredRelationshipMaintenanceForPartitions(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	owed []OwedPartition,
) (result TargetedMaintenanceResult, err error) {
	if s.Backfill.DB == nil {
		return result, fmt.Errorf("ingestion store db is required")
	}
	if s.Backfill.Beginner == nil {
		return result, fmt.Errorf("transaction beginner is required for partition-scoped maintenance")
	}
	requested := normalizeOwedPartitions(owed)
	if len(requested) == 0 {
		return result, fmt.Errorf("partition-scoped maintenance requires at least one owed partition")
	}
	if err := s.validatePassConfig(); err != nil {
		return result, err
	}

	start := time.Now()
	ctx, span, endSpan := startTargetedMaintenanceSpan(backfill.WithArgoCDScopeIndexInstruments(ctx, instruments), tracer)
	defer endSpan()
	outcomes := make(map[backfill.ScopeGenerationPartition]TargetedMaintenanceOutcomeKind, len(requested))
	defer func() {
		result.Outcomes = orderedOutcomes(requested, outcomes)
		recordTargetedMaintenance(ctx, span, instruments, start, requested, result, err)
	}()

	// Classify before any corpus read, so a superseded or inapplicable owed
	// partition is reported accurately.
	active := make(map[backfill.ScopeGenerationPartition]struct{}, len(requested))
	for _, partition := range requested {
		generationID, err := backfill.LoadActiveGenerationForScope(ctx, s.Backfill.DB, partition.ScopeID)
		if err != nil {
			return result, fmt.Errorf("read active generation for owed scope %q: %w", partition.ScopeID, err)
		}
		if generationID != partition.GenerationID {
			outcomes[partition] = TargetedMaintenanceNotActive
			continue
		}
		active[partition] = struct{}{}
	}
	if len(active) == 0 {
		return result, nil
	}
	owedRepos, err := loadActiveRepositoryGenerationsForPartitions(ctx, s.Backfill.DB, sortedPartitions(active))
	if err != nil {
		return result, fmt.Errorf("load owed repository generations: %w", err)
	}
	applicable := partitionsOfRepos(owedRepos)
	for partition := range active {
		if _, ok := applicable[partition]; !ok {
			outcomes[partition] = TargetedMaintenanceInapplicable
		}
	}

	// One canonical remote-state read per pass serves the closure (reverse
	// readers) and the write (every affected reader's evidence), #12701.
	remoteState, err := s.Backfill.LoadTerraformRemoteStateIndex(ctx)
	if err != nil {
		return result, err
	}
	catalog, _, err := backfill.LoadRepositoryCatalog(ctx, s.Backfill.DB)
	if err != nil {
		return result, fmt.Errorf("load repository catalog for partition-scoped maintenance: %w", err)
	}
	params, hasAnchors := backfill.BuildDeferredScopedFactQueryParams(catalog)
	catalogFingerprint := backfill.DeferredCatalogFingerprint(params)
	log.Printf(
		"deferred_backfill_targeted_started owed_partitions=%d owed_repositories=%d anchor_terms=%d inbound_budget_bytes=%d",
		len(requested), len(owedRepos), len(params.NonRepoIDLike)+len(params.RepoIDValues), s.InboundBudget.MaxBytes,
	)

	closure, inboundStats, err := s.resolveTargetedMaintenanceClosure(ctx, catalog, params, hasAnchors, active, remoteState)
	result.InboundRows = inboundStats.Rows
	result.InboundBytes = inboundStats.Bytes
	if err != nil {
		return result, err
	}
	result.Promoted = owedPartitionsOf(closure.promoted)
	result.Loaded = owedPartitionsOf(sortedPartitions(closure.load))
	affected := closure.affectedPartitions()
	affectedList := sortedPartitions(affected)
	result.Affected = owedPartitionsOf(affectedList)

	snapshot, snapshotConflicts := targetedMaintenanceSnapshotForPass(closure)
	result.SnapshotConflicts = snapshotConflicts
	evidenceLoad, err := s.loadTargetedMaintenanceEvidence(
		ctx, catalog, catalogFingerprint, params, hasAnchors, closure, affected, snapshot, &result,
	)
	if err != nil {
		return result, err
	}
	discovered := evidenceLoad.discovered
	skipped := evidenceLoad.skipped
	parked := evidenceLoad.parked

	// Remote-state evidence is memo-exempt: it comes from the canonical index,
	// not the loaded facts, and a memo-hit partition that gains a row is
	// un-skipped by the batch writer's inserted-row revision.
	remoteStateEvidence, remoteStateTallies := remoteStateAffectedEvidence(remoteState, closure.affectedRepos, owedRepos)
	backfill.RecordTerraformRemoteStateResolution(ctx, instruments, "targeted", len(remoteState.Reads), remoteStateTallies)
	result.RemoteStateEvidenceFacts = len(remoteStateEvidence)
	discovered = append(discovered, remoteStateEvidence...)

	evidenceBySourceRepo := make(map[string][]relationships.EvidenceFact)
	for _, evidence := range discovered {
		if strings.TrimSpace(evidence.SourceRepoID) == "" || strings.TrimSpace(evidence.TargetRepoID) == "" {
			continue
		}
		if _, ok := closure.affectedRepos[evidence.SourceRepoID]; !ok {
			continue
		}
		evidenceBySourceRepo[evidence.SourceRepoID] = append(evidenceBySourceRepo[evidence.SourceRepoID], evidence)
		result.EvidenceFacts++
	}

	// Every affected reader's remote-state evidence was resolved forward over
	// all its reads, so its stale rows under the observed generation are
	// retracted in its batch (#12724). Partitions whose source facts loaded in
	// full (hasAnchors && closure.load minus loader loadSkipped and parked)
	// also retract stale TERRAFORM_MODULE_SOURCE evidence (#13678); the plan
	// uses evidenceLoad.loadSkipped directly rather than skipped so a secondary
	// memo-gate failure over affected \ load never drops a loader memo-hit
	// exclusion.
	s.Backfill = s.Backfill.WithTerraformRemoteStateRetraction(
		backfill.TerraformRemoteStateRetractionFor(remoteState, repoIDSet(closure.affectedRepos)), instruments)
	if hasAnchors {
		s.Backfill = s.Backfill.WithTerraformModuleSourceRetraction(
			backfill.TerraformModuleSourceRetractionForTargeted(closure.load, evidenceLoad.loadSkipped, parked), instruments)
	}
	// The write revises skipped with its inserted rows (#7636; nil stays nil)
	// and owes the other contributing partitions before its memo (#11728).
	written, err := s.writeTargetedMaintenanceEvidence(ctx, closure, evidenceBySourceRepo, snapshot, catalogFingerprint, skipped)
	result.OwedRecorded, result.OwedSeconds = written.OwedRecorded, written.OwedSeconds
	if err != nil {
		return result, err
	}
	result.Published = written.Published
	skipped = written.Skipped
	reopenAffected := partitionsOutside(affectedList, parked)
	if result.Reopened, err = s.ReopenTargetedMaintenanceWorkItems(ctx, tracer, instruments, reopenAffected, skipped); err != nil {
		return result, err
	}

	for partition := range applicable {
		committed, err := s.PhaseCommitted(ctx, s.Backfill.DB, partition)
		if err != nil {
			return result, err
		}
		if committed {
			outcomes[partition] = TargetedMaintenancePublished
		} else {
			outcomes[partition] = TargetedMaintenanceRetry
		}
	}
	// An owed partition parked on its own fact-load budget holds rather
	// than fails (#11536): its healthy siblings above already committed
	// and published, and the typed refusal lets the consumer keep the
	// lease and retry at lease cadence. A parked non-owed partition does
	// not hold the owed one — the owed partition's own source facts
	// loaded in full, which is the per-partition completeness the whole
	// pass also publishes on.
	for _, partition := range requested {
		if _, isApplicable := applicable[partition]; !isApplicable {
			continue
		}
		if _, isParked := parked[partition]; isParked {
			return result, fmt.Errorf("owed partition %s/%s: %w",
				partition.ScopeID, partition.GenerationID, ErrTargetedMaintenanceFactLoadBudgetExceeded)
		}
	}
	return result, nil
}

// targetedEvidenceLoad separates the fact loader's own memo-hit set
// (loadSkipped, authoritative for destructive TERRAFORM_MODULE_SOURCE
// retraction over closure.load) from the broader reopen skip set (skipped,
// which can degrade to nil if a secondary memo lookup over affected \ load
// fails).
type targetedEvidenceLoad struct {
	discovered  []relationships.EvidenceFact
	loadSkipped map[backfill.ScopeGenerationPartition]struct{}
	skipped     map[backfill.ScopeGenerationPartition]struct{}
	parked      map[backfill.ScopeGenerationPartition]struct{}
}

// loadTargetedMaintenanceEvidence loads non-parked closure partitions, merges
// any newly parked partitions with closure.parked, derives discovered evidence
// and the reopen skip-set, and strips parked partitions from snapshot and
// skipped so they publish nothing and receive no skip-set credit (#11536).
func (s Store) loadTargetedMaintenanceEvidence(
	ctx context.Context,
	catalog []relationships.CatalogEntry,
	catalogFingerprint string,
	params backfill.DeferredScopedFactQueryParams,
	hasAnchors bool,
	closure targetedMaintenanceClosure,
	affected map[backfill.ScopeGenerationPartition]struct{},
	snapshot map[string]string,
	result *TargetedMaintenanceResult,
) (targetedEvidenceLoad, error) {
	var discovered []relationships.EvidenceFact
	var loadSkipped map[backfill.ScopeGenerationPartition]struct{}
	skipped := map[backfill.ScopeGenerationPartition]struct{}{}
	parked := make(map[backfill.ScopeGenerationPartition]struct{}, len(closure.parked))
	for partition := range closure.parked {
		parked[partition] = struct{}{}
	}
	if hasAnchors {
		loadCandidates := partitionsOutside(sortedPartitions(closure.load), closure.parked)
		var loaded []facts.Envelope
		var park *backfill.PartitionLoadPark
		var err error
		loaded, loadSkipped, park, err = s.Backfill.LoadDeferredScopedFactsAcrossPartitionsWithPark(
			ctx, s.Backfill.DB, params, loadCandidates, nil)
		if err != nil {
			return targetedEvidenceLoad{}, fmt.Errorf("load partition-scoped deferred facts: %w", err)
		}
		if !park.Empty() {
			for _, partition := range park.Partitions {
				parked[partition] = struct{}{}
			}
		}
		loaded, err = s.Backfill.AppendArgoCDGeneratorConfigFacts(ctx, s.Backfill.DB, catalog, loaded)
		if err != nil {
			return targetedEvidenceLoad{}, err
		}
		discovered = relationships.DedupeEvidenceFacts(facts.MustRelationshipDiscoverer().DiscoverEvidence(loaded, catalog))
		skipped = s.targetedMaintenanceSkipSet(ctx, catalogFingerprint, loadSkipped, closure.load, affected)
		result.SkipSetUnavailable = skipped == nil
	}
	for partition := range parked {
		delete(snapshot, partition.ScopeID)
		delete(skipped, partition)
	}
	result.Parked = owedPartitionsOf(sortedPartitions(parked))
	return targetedEvidenceLoad{
		discovered:  discovered,
		loadSkipped: loadSkipped,
		skipped:     skipped,
		parked:      parked,
	}, nil
}

// normalizeOwedPartitions trims, drops blank, de-duplicates and sorts owed.
func normalizeOwedPartitions(owed []OwedPartition) []backfill.ScopeGenerationPartition {
	set := make(map[backfill.ScopeGenerationPartition]struct{}, len(owed))
	for _, partition := range owed {
		key := backfill.ScopeGenerationPartition{
			ScopeID:      strings.TrimSpace(partition.ScopeID),
			GenerationID: strings.TrimSpace(partition.GenerationID),
		}
		if key.ScopeID == "" || key.GenerationID == "" {
			continue
		}
		set[key] = struct{}{}
	}
	return sortedPartitions(set)
}

// orderedOutcomes returns one outcome per requested partition, in request
// order; a partition the pass never classified (an operational error stopped
// it first) reports retry.
func orderedOutcomes(
	requested []backfill.ScopeGenerationPartition,
	kinds map[backfill.ScopeGenerationPartition]TargetedMaintenanceOutcomeKind,
) []TargetedMaintenanceOutcome {
	outcomes := make([]TargetedMaintenanceOutcome, 0, len(requested))
	for _, partition := range requested {
		kind, ok := kinds[partition]
		if !ok {
			kind = TargetedMaintenanceRetry
		}
		outcomes = append(outcomes, TargetedMaintenanceOutcome{
			Partition: OwedPartition(partition),
			Kind:      kind,
		})
	}
	return outcomes
}

// partitionsOfRepos returns the distinct partitions of identities.
func partitionsOfRepos(identities map[string]backfill.RepositoryGenerationIdentity) map[backfill.ScopeGenerationPartition]struct{} {
	partitions := make(map[backfill.ScopeGenerationPartition]struct{}, len(identities))
	for _, identity := range identities {
		partitions[backfill.ScopeGenerationPartition{ScopeID: identity.ScopeID, GenerationID: identity.GenerationID}] = struct{}{}
	}
	return partitions
}

// owedPartitionsOf converts internal partitions to the exported shape.
func owedPartitionsOf(partitions []backfill.ScopeGenerationPartition) []OwedPartition {
	out := make([]OwedPartition, 0, len(partitions))
	for _, partition := range partitions {
		out = append(out, OwedPartition(partition))
	}
	return out
}
