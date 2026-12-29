// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

// repoDependencyReplaceAttempts bounds the widen-and-retry loop of
// ReplaceRepoDependencyGenerationIntents. A retry happens only when a
// concurrent writer of the same generation added a row for an acceptance unit
// after the pre-lock read; each retry locks the wider set from the start.
const repoDependencyReplaceAttempts = 3

// lockRepoDependencyReplaceClaimantSQL locks the claimant deployment_mapping
// work row of a claim-fenced replace (#12724). Its predicate is
// activateResolutionGenerationForClaimSQL's claimant CTE, so the replace and
// the activation that follows it accept exactly the same claim. $1 work item,
// $2 scope, $3 generation, $4 the claim's last_attempt_at.
const lockRepoDependencyReplaceClaimantSQL = `
SELECT work_item_id
FROM fact_work_items
WHERE work_item_id = $1
  AND stage = 'reducer'
  AND scope_id = $2
  AND generation_id = $3
  AND domain = 'deployment_mapping'
  AND status IN ('claimed', 'running')
  AND last_attempt_at = $4
  AND claim_until > clock_timestamp()
FOR NO KEY UPDATE
`

var _ crossrepo.RepoDependencyIntentWriter[sharedintent.Row] = (*SharedIntentAcceptanceWriter)(nil)

// repoDependencyReplaceWidenError reports that a replace attempt pruned a row
// of an acceptance unit it had not locked. The attempt rolls back and retries
// with the wider set. It is Retryable: when the bounded loop exhausts while
// same-generation writers keep racing, the reducer item retries on its
// counted budget instead of dead-lettering on the first failure.
type repoDependencyReplaceWidenError struct{}

// Error names the widen.
func (repoDependencyReplaceWidenError) Error() string {
	return "repo-dependency replace pruned an unlocked acceptance unit"
}

// Retryable opts the exhausted widen into the reducer's retry path.
func (repoDependencyReplaceWidenError) Retryable() bool { return true }

// errRepoDependencyReplaceWiden is the comparable widen sentinel; errors.Is
// matches it through every %w wrap.
var errRepoDependencyReplaceWiden error = repoDependencyReplaceWidenError{}

// ReplaceRepoDependencyGenerationIntents makes one resolution's write of its
// generation authoritative (#12724); see crossrepo.RepoDependencyGenerationReplace[sharedintent.Row].
// Every advisory repo lock is taken, in sorted order, before any statement
// that locks a shared_projection_intents row. If a delete reports a unit
// outside the locked set, the transaction rolls back and retries with the
// wider set; it never locks incrementally.
//
// Lock order: advisory repo shared locks (sorted) -> the claimant
// fact_work_items row (claim-fenced replace only) -> shared_projection_intents,
// resolved_relationships, and relationship_candidates rows. Every transaction
// that takes a deferred-maintenance repo lock (the backfill batch and fan-in,
// the retirement fence, the acceptance-unit gate) takes it before any
// fact_work_items row lock, and this replace takes the claimant row only after
// all of its advisory locks, so the claimant lock cannot close a cycle. The
// candidate and resolved inserts run inside this transaction, so a rejected
// claim writes no row of the generation.
func (w *SharedIntentAcceptanceWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace[sharedintent.Row],
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	if w.beginner == nil {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace requires transactions")
	}
	if strings.TrimSpace(req.ScopeID) == "" || strings.TrimSpace(req.GenerationID) == "" || strings.TrimSpace(req.SourceRunID) == "" {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace requires scope, generation, and source run")
	}
	extra := map[string]struct{}{}
	for attempt := 1; ; attempt++ {
		result, widen, err := w.replaceRepoDependencyGenerationOnce(ctx, req, extra)
		if !errors.Is(err, errRepoDependencyReplaceWiden) {
			return result, err
		}
		if attempt >= repoDependencyReplaceAttempts {
			return crossrepo.RepoDependencyGenerationReplaceResult{}, fmt.Errorf("repo-dependency generation replace after %d attempts: %w", attempt, err)
		}
		for _, unit := range widen {
			extra[unit] = struct{}{}
		}
	}
}

func (w *SharedIntentAcceptanceWriter) replaceRepoDependencyGenerationOnce(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace[sharedintent.Row],
	extra map[string]struct{},
) (crossrepo.RepoDependencyGenerationReplaceResult, []string, error) {
	var result crossrepo.RepoDependencyGenerationReplaceResult
	rows := deduplicateSharedIntentRows(req.Rows)
	retractRows := make(map[string]sharedintent.Row, len(req.RetractRows))
	keepIntentIDs := make([]string, 0, len(rows)+len(req.RetractRows))
	for _, row := range rows {
		keepIntentIDs = append(keepIntentIDs, row.IntentID)
	}
	for _, row := range req.RetractRows {
		retractRows[sharedIntentAcceptanceUnitID(row)] = row
		keepIntentIDs = append(keepIntentIDs, row.IntentID)
	}
	keptSources, keptTargets, keptTypes := resolvedIdentityArrays(req.Resolved)
	keepCandidateIDs := make([]string, 0, len(req.Candidates))
	for i, candidate := range req.Candidates {
		keepCandidateIDs = append(keepCandidateIDs, pgshared.RelationshipCandidateID(req.GenerationID, i, candidate))
	}
	domain := reducercontract.DomainRepoDependency

	tx, err := w.beginner.Begin(ctx)
	if err != nil {
		return result, nil, fmt.Errorf("begin repo-dependency replace transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	lockUnits := repoDependencyAcceptanceUnitIDs(rows)
	for unit := range retractRows {
		lockUnits = append(lockUnits, unit)
	}
	for unit := range extra {
		lockUnits = append(lockUnits, unit)
	}
	orphanUnits, err := queryReplaceStrings(ctx, tx, listRepoDependencyOrphanUnitsSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID, keepIntentIDs)
	if err != nil {
		return result, nil, fmt.Errorf("list repo-dependency orphan units: %w", err)
	}
	staleSources, err := queryReplaceStrings(ctx, tx, listStaleResolvedSourcesSQL,
		req.GenerationID, keptSources, keptTargets, keptTypes)
	if err != nil {
		return result, nil, fmt.Errorf("list stale resolved sources: %w", err)
	}
	lockUnits = append(append(lockUnits, orphanUnits...), staleSources...)
	locked := make(map[string]struct{}, len(lockUnits))
	for _, repoKey := range lockstore.SortedUniqueRepoKeys(lockUnits) {
		if err := lockstore.AcquireDeferredMaintenanceRepoSharedLock(ctx, tx, repoKey); err != nil {
			return result, nil, fmt.Errorf("lock repo-dependency acceptance unit %q: %w", repoKey, err)
		}
		locked[repoKey] = struct{}{}
	}
	if err := lockRepoDependencyReplaceClaimant(ctx, tx, req); err != nil {
		return result, nil, err
	}

	prunedByUnit := map[string]map[string]struct{}{}
	// A pruned row's unit (its source repository) is recorded with its target:
	// correlation items keyed on either end read the row, and no kept row may
	// name the source once its only edge is gone, so the wake must cover both.
	notePruned := func(unit, target string) {
		if prunedByUnit[unit] == nil {
			prunedByUnit[unit] = map[string]struct{}{unit: {}}
		}
		if target != "" {
			prunedByUnit[unit][target] = struct{}{}
		}
	}
	intentPairs, err := queryReplaceStringPairs(ctx, tx, deleteRepoDependencyOrphanIntentsSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID, keepIntentIDs)
	if err != nil {
		return result, nil, fmt.Errorf("prune repo-dependency intents: %w", err)
	}
	resolvedPairs, err := queryReplaceStringPairs(ctx, tx, deleteStaleResolvedSQL,
		req.GenerationID, keptSources, keptTargets, keptTypes)
	if err != nil {
		return result, nil, fmt.Errorf("prune resolved relationships: %w", err)
	}
	var widen []string
	for _, pair := range append(intentPairs, resolvedPairs...) {
		if pair[0] == "" {
			continue
		}
		if _, ok := locked[pair[0]]; !ok {
			widen = append(widen, pair[0])
		}
		notePruned(pair[0], pair[1])
	}
	if len(widen) > 0 {
		return result, widen, errRepoDependencyReplaceWiden
	}
	candidateResult, err := tx.ExecContext(ctx, deleteStaleCandidatesSQL, req.GenerationID, keepCandidateIDs)
	if err != nil {
		return result, nil, fmt.Errorf("prune relationship candidates: %w", err)
	}
	result.PrunedIntents = int64(len(intentPairs))
	result.PrunedResolved = int64(len(resolvedPairs))
	result.PrunedCandidates, _ = candidateResult.RowsAffected()
	if result.Resolved, err = persistRepoDependencyResolution(ctx, tx, req); err != nil {
		return result, nil, err
	}

	writeRows := rows
	for _, unit := range slices.Sorted(maps.Keys(prunedByUnit)) {
		if _, ok := retractRows[unit]; ok {
			continue
		}
		// A unit that lost a row must reopen its retract row, or the
		// projection runner never retracts the pruned edge.
		if req.RetractRow == nil {
			return result, nil, fmt.Errorf("repo-dependency replace pruned acceptance unit %q with no retract row to reopen", unit)
		}
		retractRows[unit] = req.RetractRow(unit)
	}
	if err := NewSharedIntentStore(tx).UpsertIntents(ctx, writeRows); err != nil {
		return result, nil, fmt.Errorf("upsert shared intents: %w", err)
	}
	allRows := append([]sharedintent.Row(nil), writeRows...)
	for _, unit := range slices.Sorted(maps.Keys(retractRows)) {
		row := retractRows[unit]
		targets, reopen := prunedByUnit[unit]
		if err := upsertRepoDependencyRetractIntent(ctx, tx, row, slices.Sorted(maps.Keys(targets)), reopen); err != nil {
			return result, nil, err
		}
		if reopen {
			result.ReopenedRetractUnits = append(result.ReopenedRetractUnits, unit)
		}
		allRows = append(allRows, row)
	}
	if len(allRows) > 0 {
		acceptanceRows, err := buildSharedProjectionAcceptanceRows(allRows)
		if err != nil {
			return result, nil, err
		}
		start := time.Now()
		stale, err := NewSharedProjectionAcceptanceStore(tx).UpsertReportingStale(ctx, acceptanceRows)
		if err != nil {
			return result, nil, fmt.Errorf("upsert shared projection acceptance: %w", err)
		}
		recordSharedAcceptanceUpsertMetrics(ctx, w.instruments, len(acceptanceRows), time.Since(start))
		recordSharedAcceptanceStaleWrites(ctx, w.instruments, allRows, stale)
	}
	result.PrunedRepoIDs, err = queryReplaceStrings(ctx, tx, listRepoDependencyPrunedReposSQL,
		req.ScopeID, req.SourceRunID, domain, req.GenerationID)
	if err != nil {
		return result, nil, fmt.Errorf("list repo-dependency pruned repositories: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, nil, fmt.Errorf("commit repo-dependency replace transaction: %w", err)
	}
	return result, nil, nil
}

// persistRepoDependencyResolution writes the generation's candidates and
// resolved rows in the replace transaction, after the prune and under the
// claimant lock, so a fenced-out run persists none of them.
func persistRepoDependencyResolution(
	ctx context.Context,
	tx db.Transaction,
	req crossrepo.RepoDependencyGenerationReplace[sharedintent.Row],
) (crossrepo.ResolvedUpsertResult, error) {
	if err := pgshared.UpsertRelationshipCandidates(ctx, tx, req.GenerationID, req.Candidates); err != nil {
		return crossrepo.ResolvedUpsertResult{}, fmt.Errorf("persist candidates: %w", err)
	}
	resolved, err := pgshared.UpsertResolvedRelationships(ctx, tx, req.GenerationID, req.Resolved)
	if err != nil {
		return crossrepo.ResolvedUpsertResult{}, fmt.Errorf("persist resolved: %w", err)
	}
	return resolved, nil
}

// lockRepoDependencyReplaceClaimant locks the claimant work row of a
// claim-fenced replace and rejects the replace when the claim no longer holds
// it. An unfenced replace (nil Claim) locks nothing.
func lockRepoDependencyReplaceClaimant(
	ctx context.Context,
	tx db.Transaction,
	req crossrepo.RepoDependencyGenerationReplace[sharedintent.Row],
) error {
	if req.Claim == nil {
		return nil
	}
	held, err := queryReplaceStrings(ctx, tx, lockRepoDependencyReplaceClaimantSQL,
		req.Claim.WorkItemID, req.ScopeID, req.GenerationID, req.Claim.ClaimedAt.UTC())
	if err != nil {
		return fmt.Errorf("lock repo-dependency replace claimant %q: %w", req.Claim.WorkItemID, err)
	}
	if len(held) == 0 {
		return reducercontract.ErrExecutionClaimRejected
	}
	return nil
}
