// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// This file holds the over-limit chunk query runners (#7981, #10020). They
// lived in generation_retention_row_counts_sql.go until #8300 split that
// file over the 500-line cap: the page reader sizes the batch's deletes,
// and the prune counter scans one chunk prune into its destinations. The
// deletes run in committed #10020 predrain batches before the prune
// transaction opens; no page ever drains under the narrow lock.

// priorFailureWorkSQL aliases the canonical fragment in internal/pgshared
// under the identifier the supersede guards match in writer statements.
const priorFailureWorkSQL = pgshared.PriorFailureWorkSQL

// queryChunkPage reads one oldest-first #7981 over-limit fact page, a bounded
// read sizing the batch's deletes like the counts above. The page's deletes
// run in committed #10020 predrain batches before the prune transaction
// opens; no page ever drains under the narrow lock.
func queryChunkPage(
	ctx context.Context,
	tx db.Transaction,
	candidate Candidate,
	chunkRows int,
) (retentionChunkPage, error) {
	rows, err := tx.QueryContext(ctx, ChunkPageQuery,
		candidate.ScopeID, candidate.GenerationID, chunkRows)
	if err != nil {
		return retentionChunkPage{}, fmt.Errorf("generation retention: page chunk facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var page retentionChunkPage
	for rows.Next() {
		var id, kind, repoID, path, entityID, family string
		var tombstone bool
		if err := rows.Scan(&id, &kind, &tombstone, &repoID, &path, &entityID, &family); err != nil {
			return retentionChunkPage{}, fmt.Errorf("generation retention: scan chunk page: %w", err)
		}
		page.ids = append(page.ids, id)
		page.families = append(page.families, family)
		switch {
		case !tombstone && kind == "file" && repoID != "" && path != "":
			page.fileRepos = append(page.fileRepos, repoID)
			page.filePaths = append(page.filePaths, path)
		case !tombstone && kind == "content_entity" && repoID != "" && entityID != "":
			page.entityRepos = append(page.entityRepos, repoID)
			page.entityIDs = append(page.entityIDs, entityID)
		}
	}
	if err := rows.Err(); err != nil {
		return retentionChunkPage{}, fmt.Errorf("generation retention: page chunk facts: %w", err)
	}
	return page, nil
}

// lockChunkPredrainTarget re-checks target's eligibility, locks its
// scope_generations and ingestion_scopes rows (FOR UPDATE on generation +
// FOR NO KEY UPDATE on scope for failed-class targets so concurrent FK
// inserts into fact_work_items cannot slip past recheckChunkPredrainWork
// before fenceFailedGenerationForPredrain commits; FOR NO KEY UPDATE on both
// for superseded classes), and immediately locks its fact_work_items rows
// FOR NO KEY UPDATE NOWAIT to recheck protected work and the write-start
// marker (#12049, #13568). A non-empty stop reason rolls back the batch
// without deleting any rows.
func (s GenerationRetentionStore) lockChunkPredrainTarget(
	ctx context.Context,
	tx db.Transaction,
	now time.Time,
	policy GenerationRetentionPolicy,
	target Candidate,
) (string, ChunkPredrainStopReason, error) {
	lockQuery := ChunkPredrainLockQuery
	if normalizeRetentionClass(target.RetentionClass) == GenerationRetentionClassFailed {
		lockQuery = ChunkPredrainFailedLockQuery
	}
	locked, stop, err := queryChunkPredrainLock(ctx, tx, lockQuery, now, policy, target)
	if err != nil || stop != "" {
		return "", stop, err
	}
	// Defensive upgrade: if a caller omitted RetentionClass on a failed-class
	// generation, re-lock with ChunkPredrainFailedLockQuery so scope_generations
	// always holds FOR UPDATE before recheckChunkPredrainWork runs.
	if lockQuery != ChunkPredrainFailedLockQuery &&
		normalizeRetentionClass(locked.RetentionClass) == GenerationRetentionClassFailed {
		locked, stop, err = queryChunkPredrainLock(ctx, tx, ChunkPredrainFailedLockQuery, now, policy, target)
		if err != nil || stop != "" {
			return "", stop, err
		}
	}
	if s.BeforeChunkPredrainWorkRecheck != nil {
		s.BeforeChunkPredrainWorkRecheck()
	}
	rejected, err := recheckChunkPredrainWork(ctx, tx, target)
	if err != nil {
		if coordination.IsLockNotAvailable(err) {
			return "", ChunkPredrainStopRowBusy, nil
		}
		return "", "", err
	}
	if rejected {
		return "", ChunkPredrainStopIneligible, nil
	}
	return locked.RetentionClass, "", nil
}

func queryChunkPredrainLock(
	ctx context.Context,
	tx db.Transaction,
	lockQuery string,
	now time.Time,
	policy GenerationRetentionPolicy,
	target Candidate,
) (Candidate, ChunkPredrainStopReason, error) {
	rows, err := tx.QueryContext(ctx, lockQuery,
		policy.TargetedLockArgs(now, []string{}, []string{target.ScopeID}, []string{target.GenerationID})...)
	if err != nil {
		return Candidate{}, "", fmt.Errorf("generation retention: lock chunk predrain batch: %w", err)
	}
	members, err := ScanCandidates(rows)
	if err != nil {
		return Candidate{}, "", fmt.Errorf("generation retention: lock chunk predrain batch: %w", err)
	}
	var matched Candidate
	eligible := false
	for _, member := range members {
		switch {
		case member.Uncovered || member.DeltaProtected:
			return Candidate{}, ChunkPredrainStopIneligible, nil
		case member.GenerationID == target.GenerationID:
			matched = member
			eligible = true
		}
	}
	if !eligible {
		return Candidate{}, ChunkPredrainStopRowBusy, nil
	}
	return matched, "", nil
}

// recheckChunkPredrainWork locks target's fact_work_items rows FOR NO KEY
// UPDATE NOWAIT in work_item_id COLLATE "C" order and reports whether target
// now has protected work or an uncovered write-start marker (#12049).
func recheckChunkPredrainWork(ctx context.Context, tx db.Transaction, target Candidate) (bool, error) {
	rows, err := tx.QueryContext(ctx, generationRetentionChunkPredrainWorkLockQuery,
		[]string{target.GenerationID}, []string{target.ScopeID})
	if err != nil {
		return false, fmt.Errorf("generation retention: recheck chunk predrain work: %w", err)
	}
	rejected := rows.Next()
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil {
		return false, fmt.Errorf("generation retention: recheck chunk predrain work: %w", rowErr)
	}
	return rejected, nil
}

// fenceFailedGenerationForPredrainMarker tags fenceFailedGenerationForPredrainQuery
// so pg_stat_statements and unit test doubles identify the atomic predrain fence.
const fenceFailedGenerationForPredrainMarker = "-- retention: fence failed generation before predrain delete"

// fenceFailedGenerationForPredrainQuery durably fences an eligible never-activated
// failed generation out of every replay and refinalize path inside the same
// predrain batch transaction that commits its first irreversible fact_records
// or supports deletion (#12049). It sets scope_generations.status = 'superseded',
// backfills superseded_at = COALESCE(superseded_at, ingested_at) so a rolled-back
// prior release can still select and prune the generation cleanly, and records
// payload->>'retention_predrain_fenced' = 'true' so this release keeps the row in
// the failed retention class without occupying a superseded_rank rollback slot.
// It also marks the generation's already-locked terminal (dead_letter, failed)
// fact_work_items rows superseded while folding prior failure evidence via
// priorFailureWorkSQL (#7320) so a concurrent ReplayFailedWorkItems whose
// snapshot predated this commit drops the row under PostgreSQL Read Committed
// EvalPlanQual.
const fenceFailedGenerationForPredrainQuery = fenceFailedGenerationForPredrainMarker + `
WITH fenced_generation AS (
    UPDATE scope_generations
    SET status = 'superseded',
        superseded_at = COALESCE(superseded_at, ingested_at),
        payload = COALESCE(payload, '{}'::jsonb) || jsonb_build_object('retention_predrain_fenced', true)
    WHERE scope_id = $1
      AND generation_id = $2
      AND status = 'failed'
      AND activated_at IS NULL
      AND superseded_at IS NULL
    RETURNING generation_id
)
UPDATE fact_work_items AS work
SET status = 'superseded',
    lease_owner = NULL,
    claim_until = NULL,
    failure_class = 'generation_retention_predrain_fenced',
    failure_details = jsonb_build_object(
        'retention_predrain_fence', true,
        'scope_id', work.scope_id,
        'generation_id', work.generation_id
    ) || ` + priorFailureWorkSQL + `,
    updated_at = $3
WHERE work.generation_id IN (SELECT generation_id FROM fenced_generation)
  AND work.status IN ('dead_letter', 'failed')
`

// fenceFailedGenerationForPredrain durably fences a never-activated failed
// generation (and its already-locked dead_letter/failed work items) to
// superseded with superseded_at = ingested_at and payload.retention_predrain_fenced
// = true inside the predrain batch transaction before committing any
// irreversible fact or supports deletion (#12049).
func fenceFailedGenerationForPredrain(
	ctx context.Context,
	tx db.Transaction,
	target Candidate,
	now time.Time,
) error {
	if normalizeRetentionClass(target.RetentionClass) != GenerationRetentionClassFailed {
		return nil
	}
	if _, err := tx.ExecContext(ctx, fenceFailedGenerationForPredrainQuery,
		target.ScopeID, target.GenerationID, now); err != nil {
		return fmt.Errorf("generation retention: fence failed generation before predrain delete: %w", err)
	}
	return nil
}

// ChunkCounts reports one bounded over-limit chunk prune: the
// fact, supports, and content rows removed, by RowsPruned table name.
type ChunkCounts struct {
	FactsDeleted     int64
	supportsDeleted  int64
	filesPruned      int64
	referencesPruned int64
	entitiesPruned   int64
	mirrorPruned     int64
	// secretLinesPruned counts the secret lines the file delete's FK cascade
	// removed; the recount sees post-drain zeros, so the pass reports them
	// here for an exact per-pass total.
	secretLinesPruned int64
	factKeysPruned    map[string]int64 // #7420 key sidecar rows, by table
}

// rows reports every fact, supports, and content row one drained chunk removed,
// so one budget number bounds the pass's pre-delete work.
func (c ChunkCounts) rows() int64 {
	total := c.FactsDeleted + c.supportsDeleted + c.filesPruned + c.referencesPruned + c.entitiesPruned + c.mirrorPruned + c.secretLinesPruned
	for _, rows := range c.factKeysPruned {
		total += rows
	}
	return total
}

// merged folds one batch's drained rows into the generation's aggregate.
func (c ChunkCounts) merged(other ChunkCounts) ChunkCounts {
	out := c
	out.FactsDeleted += other.FactsDeleted
	out.supportsDeleted += other.supportsDeleted
	out.filesPruned += other.filesPruned
	out.referencesPruned += other.referencesPruned
	out.entitiesPruned += other.entitiesPruned
	out.mirrorPruned += other.mirrorPruned
	out.secretLinesPruned += other.secretLinesPruned
	if other.factKeysPruned != nil {
		if out.factKeysPruned == nil {
			out.factKeysPruned = make(map[string]int64, len(other.factKeysPruned))
		}
		for table, rows := range other.factKeysPruned {
			out.factKeysPruned[table] += rows
		}
	}
	return out
}

// queryChunkPruneCounts runs one chunk content prune and scans its one
// count row into the given destinations.
func queryChunkPruneCounts(
	ctx context.Context,
	tx db.Transaction,
	statement string,
	keysA, keysB []string,
	counts ...*int64,
) error {
	rows, err := tx.QueryContext(ctx, statement, keysA, keysB)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	values := make([]any, len(counts))
	for i, count := range counts {
		values[i] = count
	}
	if !rows.Next() {
		return fmt.Errorf("generation retention: chunk prune returned no count row")
	}
	if err := rows.Scan(values...); err != nil {
		return fmt.Errorf("generation retention: scan chunk prune counts: %w", err)
	}
	return rows.Err()
}

// Progressive counting window (#10525 PR-2): bounded oldest-first batch
// sizing for retention, next to the chunk-target diversion for counts above.

// progressivePlanningWindowOwnFactsCap bounds the initial planning-count
// window (#10525 PR-2): the maximal oldest-first prefix whose cumulative
// prescreen own-facts stay within one default batch budget. Own facts are a
// subset of the rows outside the ledger and every count arm is non-negative,
// so the prefix estimates at most one batch; the extension loop below still
// admits a batch the estimate undershoots.
const progressivePlanningWindowOwnFactsCap = int64(defaultGenerationRetentionRowLimit)

// progressivePlanningWindow returns the end offset of the initial counting
// window over countable (oldest first): the maximal prefix whose cumulative
// prescreen own-facts stay within the cap, always at least one generation so
// an over-budget head still makes progress. Generations missing from ownFacts
// count as zero, as in prescreenOwnFacts.
func progressivePlanningWindow(countable []Candidate, ownFacts map[string]int64) int {
	if len(countable) == 0 {
		return 0
	}
	end := 1
	var cumulative int64
	for i, candidate := range countable {
		cumulative += ownFacts[candidate.GenerationID]
		if cumulative > progressivePlanningWindowOwnFactsCap {
			return max(i, 1)
		}
		end = i + 1
	}
	return end
}

// progressivePlanningCount plans the batch with a bounded window of counts
// (#10525 PR-2, arbiter verdict A): the planning count is a batch-choosing
// heuristic, and the re-check on the final window plus the re-lock's
// mandatory recount stay the prune authorities.
//
// It counts the initial window, then doubles it (capped at the countable
// set) and recounts the whole prefix, discarding the narrower counts: key
// attribution changes with the counted set, so a narrower count must never
// be reused for a wider window. It extends while the fit selects nothing
// with candidates left (liveness: an over-limit head never stalls the tail)
// or while nothing is skipped with the total under the limit (room left),
// and stops on a skip, on the limit, or on exhaustion. Every window count
// runs unlocked, where selectPrunableCandidates calls this; ScopeLockHold
// still spans only the re-lock onward.
//
// The intermediate fits are heuristic only and never tally: only the final
// recheckRetentionBatch, unchanged, tallies the final window's skips.
func (s GenerationRetentionStore) progressivePlanningCount(
	ctx context.Context,
	tx db.Transaction,
	countable []Candidate,
	ownFacts map[string]int64,
	rowLimit int,
	result *GenerationRetentionResult,
) ([]Candidate, map[string]int64, map[string]map[string]int64, error) {
	end := progressivePlanningWindow(countable, ownFacts)
	for {
		window := countable[:end]
		phaseStart := time.Now()
		_, eventRowCounts, _, err := s.CountRows(ctx, tx, retentionScopeIDs(window), retentionGenerationIDs(window))
		result.PhaseDurations[GenerationRetentionPhaseCountRows] += time.Since(phaseStart)
		if err != nil {
			return nil, nil, nil, err
		}
		selected, selectedRows, _, skipped := selectCandidatesWithinRowLimit(window, eventRowCounts, rowLimit)
		if end >= len(countable) || (len(selected) > 0 &&
			(len(skipped) > 0 || generationRetentionRowsTotal(selectedRows) >= int64(rowLimit))) {
			return s.recheckRetentionBatch(ctx, tx, window, eventRowCounts, rowLimit, result)
		}
		end = min(end*2, len(countable))
	}
}
