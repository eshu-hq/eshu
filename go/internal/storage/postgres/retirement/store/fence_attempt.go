// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
)

// errRetirementFenceMarkableReducerRowsRemain signals that a phantom pending
// or live-leased reducer row landed between the row-lock fence and step 8
// (for example from a rolling-upgrade binary without the shared enqueue
// advisory lock). fenceAttempt maps this sentinel to a bounded restart rather
// than a terminal failure.
var errRetirementFenceMarkableReducerRowsRemain = errors.New("retirement fence assertion: markable reducer rows remain")

// fenceAttempt runs steps 3 to 8 in one transaction. It reports restart
// when a live lease, retryable lock contention (55P03/40P01), or a phantom
// markable reducer row rolled the attempt back and the caller must restart at
// step 1 inside the deadline.
func (f RetirementFencer) fenceAttempt(
	ctx context.Context,
	opts FenceOptions,
	deadline time.Time,
	req FenceRequest,
	repoIDs []string,
) (FenceResult, bool, error) {
	tx, err := f.beginner.Begin(ctx)
	if err != nil {
		return FenceResult{}, false, fmt.Errorf("retirement fence begin: %w", err)
	}
	rolledBack := false
	rollback := func() {
		if !rolledBack {
			rolledBack = true
			_ = tx.Rollback()
		}
	}
	// Every return below funnels through this deferred rollback: helpers
	// report restart or error without rolling back themselves, and the
	// commit marks the transaction handed over.
	defer rollback()

	advisoryBudget := time.Until(deadline) - retirementFenceReserve
	if advisoryBudget <= 0 {
		return FenceResult{}, false, &FenceBlockedError{
			Reason: FenceReasonLockTimeout, RepoIDs: repoIDs,
			Detail: "no remaining deadline for the advisory wait plus the fence reserve",
		}
	}
	acquired, restart, err := f.fenceAcquire(ctx, tx, req, repoIDs, advisoryBudget)
	if err != nil || restart {
		return FenceResult{}, restart, err
	}
	// In-fence capture (#10822 S1): the scope row locks are held and the
	// active pointers still name the live generations, so the graph keys
	// derive from the exact rows fenceApplyMarks is about to fence. After
	// the null, retirementCaptureRootSQL's active-generation arm reads
	// nothing, so this must run here, inside the same transaction.
	captured := make(map[string]GraphRetractKeys, len(req.Retirements))
	for _, retirement := range req.Retirements {
		keys, err := CaptureGraphRetractKeys(ctx, tx, retirement.RepoID)
		if err != nil {
			if isFenceRetryableLockError(err) {
				return FenceResult{}, true, nil
			}
			return FenceResult{}, false, fmt.Errorf("retirement fence capture graph keys %s: %w", retirement.RepoID, err)
		}
		captured[retirement.RepoID] = keys
	}
	marked, restart, err := f.fenceApplyMarks(ctx, tx, repoIDs, acquired)
	if err != nil || restart {
		return FenceResult{}, restart, err
	}

	records, err := f.writeMarkers(ctx, tx, req, captured)
	if err != nil {
		if isFenceRetryableLockError(err) {
			return FenceResult{}, true, nil
		}
		return FenceResult{}, false, err
	}

	if err := assertRetirementFenced(ctx, tx, acquired.scopeIDs); err != nil {
		if isFenceRetryableLockError(err) || errors.Is(err, errRetirementFenceMarkableReducerRowsRemain) {
			return FenceResult{}, true, nil
		}
		return FenceResult{}, false, err
	}
	if err := tx.Commit(); err != nil {
		if isFenceRetryableLockError(err) {
			return FenceResult{}, true, nil
		}
		return FenceResult{}, false, fmt.Errorf("retirement fence commit: %w", err)
	}
	rolledBack = true

	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.RetirementID)
	}
	result := FenceResult{
		RetirementIDs:       ids,
		RepoIDs:             repoIDs,
		ScopeIDs:            acquired.scopeIDs,
		GenerationsFenced:   marked.generations,
		ProjectorRowsMarked: marked.projectorRows,
		ReducerRowsMarked:   marked.reducerRows,
	}
	opts.Logger.InfoContext(ctx, "repository retirement fenced",
		slog.String("outcome", "fenced"),
		slog.Any("repo_ids", repoIDs),
		slog.Any("scope_ids", acquired.scopeIDs),
		slog.Int64("locked_work_items", acquired.lockedWorkItems),
		slog.Int64("generations_fenced", marked.generations),
		slog.Int64("projector_rows_marked", marked.projectorRows),
		slog.Int64("reducer_rows_marked", marked.reducerRows),
	)
	return result, false, nil
}

// fenceAcquired carries the authoritative under-lock scope set, the
// materialized step-4 pair set the marks bind, and the locked work-item count.
type fenceAcquired struct {
	scopeIDs        []string
	pairs           generationPairs
	lockedWorkItems int64
}

// fenceAcquire runs fence steps 3 to 6: the advisory key wait, the scope
// row locks with the marker-scope check, the under-lock budget recheck,
// and the 1s ordered per-scope FOR NO KEY UPDATE row locks with the
// live-lease recheck. Retryable lock contention (55P03/40P01) or a live
// lease reports restart; anything else is terminal for the attempt.
func (f RetirementFencer) fenceAcquire(
	ctx context.Context,
	tx db.Transaction,
	req FenceRequest,
	repoIDs []string,
	advisoryBudget time.Duration,
) (fenceAcquired, bool, error) {
	if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)", lockTimeoutSetting(advisoryBudget)); err != nil {
		return fenceAcquired{}, false, fmt.Errorf("retirement fence advisory lock timeout: %w", err)
	}
	if err := lockstore.AcquireDeferredMaintenanceRepoExclusiveLocks(ctx, tx, repoIDs); err != nil {
		if isFenceRetryableLockError(err) {
			return fenceAcquired{}, true, nil
		}
		return fenceAcquired{}, false, fmt.Errorf("retirement fence advisory key: %w", err)
	}

	scopeIDs, err := scanScopeIDs(ctx, tx, fenceLockScopesQuery, repoIDs)
	if err != nil {
		return fenceAcquired{}, false, err
	}
	locked := make(map[string]struct{}, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		locked[scopeID] = struct{}{}
	}
	for _, retirement := range req.Retirements {
		if _, ok := locked[retirement.ScopeID]; !ok {
			return fenceAcquired{}, false, fmt.Errorf(
				"retirement fence: marker scope %q is not a locked scope of %q",
				retirement.ScopeID, retirement.RepoID)
		}
	}
	if f.GoEvidenceFencer != nil {
		hasActiveGo, err := hasActiveGoEvidenceScopes(ctx, tx, scopeIDs)
		if err != nil {
			return fenceAcquired{}, false, err
		}
		if hasActiveGo {
			// A go-reachability successor activated between the pre-tx Go fence
			// and this scope lock; roll back and restart so the Go fence
			// retracts it and reopens holders before retirement nulls the
			// pointer (#11357).
			return fenceAcquired{}, true, nil
		}
	}
	pairs, err := scanGenerationPairs(ctx, tx, fenceGenerationPairsQuery, scopeIDs)
	if err != nil {
		return fenceAcquired{}, false, err
	}
	if int64(len(pairs)) > RetirementFenceMaxGenerations {
		budgets, generations, reducerRows, err := scanUnderLockBudgets(ctx, tx, scopeIDs)
		if err != nil {
			return fenceAcquired{}, false, err
		}
		return fenceAcquired{}, false, &FenceBlockedError{
			Reason: FenceReasonRequestTooLarge, RepoIDs: repoIDs,
			Generations: generations, ReducerRows: reducerRows, PerRepo: budgets,
			Detail: "under-lock generation set exceeds the request budget",
		}
	}
	reducerRows, err := pgshared.ScanSingleCount(ctx, tx, fenceReducerRowCountQuery, scopeIDs)
	if err != nil {
		return fenceAcquired{}, false, err
	}
	if reducerRows > RetirementFenceMaxReducerRows {
		budgets, generations, budgetRows, err := scanUnderLockBudgets(ctx, tx, scopeIDs)
		if err != nil {
			return fenceAcquired{}, false, err
		}
		return fenceAcquired{}, false, &FenceBlockedError{
			Reason: FenceReasonRequestTooLarge, RepoIDs: repoIDs,
			Generations: generations, ReducerRows: budgetRows, PerRepo: budgets,
			Detail: "under-lock reducer row set exceeds the request budget",
		}
	}

	// The 1s ordered per-scope FOR NO KEY UPDATE row lock + exclusive per-scope
	// advisory lock + second row-lock pass: taking fact_work_items row locks
	// BEFORE the scope advisory lock preserves the global lock order
	// (rows -> scope advisory lock) so Ack->Enqueue transactions cannot deadlock
	// with the fence. Once the exclusive per-scope advisory lock is held, no new
	// ReducerQueue.Enqueue can insert for target scopes until commit, and the
	// second row-lock pass locks any row inserted in the pass-1-to-advisory gap.
	// Claim queries use FOR UPDATE SKIP LOCKED and skip these target rows without
	// blocking unrelated scopes, while any contention (55P03/40P01) rolls back
	// and restarts at step 1 inside the fence budget.
	if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', '1s', true)"); err != nil {
		return fenceAcquired{}, false, fmt.Errorf("retirement fence lock timeout: %w", err)
	}
	if _, err := pgshared.ScanSingleCount(ctx, tx, fenceLockWorkItemsQuery, scopeIDs); err != nil {
		if isFenceRetryableLockError(err) {
			return fenceAcquired{}, true, nil
		}
		return fenceAcquired{}, false, fmt.Errorf("retirement fence lock work items: %w", err)
	}
	if err := lockstore.AcquireReducerWorkItemScopeFenceExclusiveLocks(ctx, tx, scopeIDs); err != nil {
		if isFenceRetryableLockError(err) {
			return fenceAcquired{}, true, nil
		}
		return fenceAcquired{}, false, fmt.Errorf("retirement fence reducer scope advisory lock: %w", err)
	}
	lockedWorkItems, err := pgshared.ScanSingleCount(ctx, tx, fenceLockWorkItemsQuery, scopeIDs)
	if err != nil {
		if isFenceRetryableLockError(err) {
			return fenceAcquired{}, true, nil
		}
		return fenceAcquired{}, false, fmt.Errorf("retirement fence lock work items recheck: %w", err)
	}
	live, err := hasTxRows(ctx, tx, fenceRecheckLiveLeasesQuery, scopeIDs)
	if err != nil {
		if isFenceRetryableLockError(err) {
			return fenceAcquired{}, true, nil
		}
		return fenceAcquired{}, false, err
	}
	if live {
		// A lease went live after the drain: restart at step 1 inside
		// the deadline so the drain waits for it.
		return fenceAcquired{}, true, nil
	}
	return fenceAcquired{scopeIDs: scopeIDs, pairs: pairs, lockedWorkItems: lockedWorkItems}, false, nil
}

// fenceMarked counts the step-7 writes.
type fenceMarked struct {
	generations   int64
	projectorRows int64
	reducerRows   int64
}

// fenceApplyMarks runs fence steps 7a to 7e: supersede generations, null
// the active pointers, mark projector rows by the step-4 pairs, mark
// reducer rows by scope, and drop reindex requests. Retryable lock contention
// (55P03/40P01) reports restart; anything else is terminal for the attempt.
func (f RetirementFencer) fenceApplyMarks(
	ctx context.Context,
	tx db.Transaction,
	repoIDs []string,
	acquired fenceAcquired,
) (fenceMarked, bool, error) {
	generations, err := execCount(ctx, tx, fenceSupersedeGenerationsQuery, acquired.scopeIDs)
	if err != nil {
		if isFenceRetryableLockError(err) {
			return fenceMarked{}, true, nil
		}
		return fenceMarked{}, false, fmt.Errorf("retirement fence supersede generations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, fenceNullActivePointerQuery, repoIDs); err != nil {
		if isFenceRetryableLockError(err) {
			return fenceMarked{}, true, nil
		}
		return fenceMarked{}, false, fmt.Errorf("retirement fence null active pointer: %w", err)
	}
	var projectorRows int64
	if len(acquired.pairs) > 0 {
		projectorRows, err = execCount(ctx, tx, fenceMarkProjectorRowsQuery, acquired.pairs.scopeIDs(), acquired.pairs.generationIDs())
		if err != nil {
			if isFenceRetryableLockError(err) {
				return fenceMarked{}, true, nil
			}
			return fenceMarked{}, false, fmt.Errorf("retirement fence mark projector rows: %w", err)
		}
	}
	reducerRows, err := pgshared.QueryTerminalMatchCount(ctx, tx, "retirement fence mark reducer rows", fenceMarkReducerRowsQuery, acquired.scopeIDs)
	if err != nil {
		if isFenceRetryableLockError(err) {
			return fenceMarked{}, true, nil
		}
		return fenceMarked{}, false, err
	}
	if _, err := tx.ExecContext(ctx, fenceDeleteReindexRequestsQuery, acquired.scopeIDs); err != nil {
		if isFenceRetryableLockError(err) {
			return fenceMarked{}, true, nil
		}
		return fenceMarked{}, false, fmt.Errorf("retirement fence delete reindex requests: %w", err)
	}
	return fenceMarked{generations: generations, projectorRows: projectorRows, reducerRows: reducerRows}, false, nil
}

// retirementStampFencedSQL stamps the fence commit on one tombstone row
// (#10822 S1): fenced_at once, and the in-fence graph capture write-once
// (an existing root or a non-empty scope array from an earlier fence or
// capture wins over this fence's re-derivation, matching the 2c seam).
const retirementStampFencedSQL = `UPDATE repository_retirements
		SET fenced_at = COALESCE(fenced_at, NOW()),
		    graph_repo_root = COALESCE(graph_repo_root, $2),
		    graph_scope_ids = CASE WHEN jsonb_array_length(graph_scope_ids) > 0
		                           THEN graph_scope_ids ELSE $3::jsonb END,
		    updated_at = NOW()
		WHERE retirement_id = $1 AND readmitted_at IS NULL`

// writeMarkers commits one pending/fenced tombstone row per repository
// (7g). A repeated idempotency key resumes the existing open row instead
// of opening a second retirement. Each marker is then stamped with
// fenced_at and the in-fence capture for its repository (#10822 S1), in
// the same transaction, so a committed fence always carries both.
func (f RetirementFencer) writeMarkers(
	ctx context.Context,
	tx db.Transaction,
	req FenceRequest,
	captured map[string]GraphRetractKeys,
) ([]RetirementRecord, error) {
	records := make([]RetirementRecord, 0, len(req.Retirements))
	for _, retirement := range req.Retirements {
		record, err := insertRetirementMarker(ctx, tx, RetirementRequest{
			RetirementID:       retirement.RetirementID,
			RepoID:             retirement.RepoID,
			ScopeID:            retirement.ScopeID,
			ReasonCode:         req.ReasonCode,
			ReasonHash:         req.ReasonHash,
			ActorClass:         req.ActorClass,
			ActorIDHash:        req.ActorIDHash,
			IdempotencyKeyHash: req.IdempotencyKeyHash,
		})
		if err != nil {
			return nil, err
		}
		if err := stampRetirementFenced(ctx, tx, record.RetirementID, captured[retirement.RepoID]); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

// stampRetirementFenced writes fenced_at and the write-once capture on one
// open tombstone row inside the fence transaction.
func stampRetirementFenced(ctx context.Context, tx db.Transaction, retirementID string, keys GraphRetractKeys) error {
	scopeIDs, err := json.Marshal(keys.ScopeIDs)
	if err != nil {
		return fmt.Errorf("retirement fence stamp marshal scopes: %w", err)
	}
	var root any
	if keys.Root != "" {
		root = keys.Root
	}
	result, err := tx.ExecContext(ctx, retirementStampFencedSQL, retirementID, root, string(scopeIDs))
	if err != nil {
		return fmt.Errorf("retirement fence stamp %s: %w", retirementID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("retirement fence stamp rows %s: %w", retirementID, err)
	}
	if affected != 1 {
		return fmt.Errorf("retirement fence stamp %s: updated %d rows, want 1", retirementID, affected)
	}
	return nil
}

// insertRetirementMarker opens one pending/fenced tombstone row inside the
// fence transaction. It shares markRetirement with InsertPending, so the
// fence marker and the operator tombstone can never drift apart. A repeated
// idempotency key returns the existing open row. SQLDB.Begin passes no
// options, so the fence transaction runs at the server's default isolation,
// READ COMMITTED unless an operator changed default_transaction_isolation.
// The follow-up open-row read relies on READ COMMITTED; under REPEATABLE READ
// the insert fails with 40001 instead (see retirementOpenRowSQL). The fence
// holds the per-repository advisory keys, the scope row locks, and ordered
// FOR NO KEY UPDATE row locks on the target scopes' non-terminal
// fact_work_items rows here; the marker takes no lock on the tombstone row.
func insertRetirementMarker(
	ctx context.Context,
	tx db.Transaction,
	req RetirementRequest,
) (RetirementRecord, error) {
	return markRetirement(ctx, tx, req)
}

// assertRetirementFenced is the step-8 fence assertion: after the marks,
// no live generation, no markable reducer row, and no live lease of the scopes
// may remain. Remaining live generations fail terminally; remaining markable
// reducer rows or live leases (e.g. from rolling-upgrade skew) return
// errRetirementFenceMarkableReducerRowsRemain so fenceAttempt restarts cleanly.
func assertRetirementFenced(ctx context.Context, tx db.Transaction, scopeIDs []string) error {
	live, err := pgshared.ScanSingleCount(ctx, tx, fenceAssertLiveGenerationsQuery, scopeIDs)
	if err != nil {
		return err
	}
	if live != 0 {
		return fmt.Errorf("retirement fence assertion: %d live generations remain", live)
	}
	markable, err := pgshared.ScanSingleCount(ctx, tx, fenceReducerRowCountQuery, scopeIDs)
	if err != nil {
		return err
	}
	if markable != 0 {
		return fmt.Errorf("%w: %d remain", errRetirementFenceMarkableReducerRowsRemain, markable)
	}
	liveLease, err := hasTxRows(ctx, tx, fenceRecheckLiveLeasesQuery, scopeIDs)
	if err != nil {
		return err
	}
	if liveLease {
		return fmt.Errorf("%w: live lease remains", errRetirementFenceMarkableReducerRowsRemain)
	}
	return nil
}
