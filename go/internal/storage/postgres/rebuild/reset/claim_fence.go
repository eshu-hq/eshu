// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reset

import (
	"context"
	"fmt"
	"sync"
	"time"

	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
)

const (
	// RefinalizeClaimFenceLockTimeout bounds one attempt to acquire the
	// transaction-scoped queue claim fence.
	RefinalizeClaimFenceLockTimeout = time.Second

	// DefaultRefinalizeClaimFenceRetryBudget bounds cumulative fence contention,
	// including the first timed-out lock attempt.
	DefaultRefinalizeClaimFenceRetryBudget = 30 * time.Second
)

// FenceAdmissionBudget bounds the time spent acquiring the reducer claim
// fence. Its context remains usable through commit after admission succeeds.
type FenceAdmissionBudget struct {
	parent   context.Context
	ctx      context.Context
	cancel   context.CancelFunc
	budget   time.Duration
	mu       sync.Mutex
	started  time.Time
	deadline time.Time
	timer    *time.Timer
	admitted bool
	expired  bool
	closed   bool
}

// NewFenceAdmissionBudget creates a caller-cancelable fence admission context.
// The timer starts at the first row-lock fence attempt, not at transaction start.
func NewFenceAdmissionBudget(parent context.Context, budget time.Duration) *FenceAdmissionBudget {
	if budget <= 0 {
		budget = DefaultRefinalizeClaimFenceRetryBudget
	}
	ctx, cancel := context.WithCancel(parent)
	return &FenceAdmissionBudget{parent: parent, ctx: ctx, cancel: cancel, budget: budget}
}

// Context returns the context used for transaction acquisition and statements.
func (b *FenceAdmissionBudget) Context() context.Context { return b.ctx }

// Elapsed reports time since the first fence lock attempt, or zero beforehand.
func (b *FenceAdmissionBudget) Elapsed() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started.IsZero() {
		return 0
	}
	return time.Since(b.started)
}

// Expired reports whether admission lost the deadline race.
func (b *FenceAdmissionBudget) Expired() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.expireIfDueLocked()
}

// Close stops the deadline timer and releases the child context.
func (b *FenceAdmissionBudget) Close() {
	b.mu.Lock()
	b.closed = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	b.cancel()
}

func (b *FenceAdmissionBudget) start() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.admitted || !b.started.IsZero() {
		return
	}
	b.started = time.Now()
	b.deadline = b.started.Add(b.budget)
	b.timer = time.AfterFunc(b.budget, b.expire)
}

func (b *FenceAdmissionBudget) admit() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.parent.Err(); err != nil {
		return err
	}
	if b.started.IsZero() {
		return fmt.Errorf("refinalize fence admission was not started")
	}
	if b.expireIfDueLocked() {
		return fmt.Errorf("refinalize fence admission budget expired")
	}
	b.admitted = true
	if b.timer != nil {
		b.timer.Stop()
	}
	return nil
}

func (b *FenceAdmissionBudget) expire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.expireIfDueLocked() || b.admitted || b.closed {
		return
	}
	b.timer = time.AfterFunc(time.Until(b.deadline), b.expire)
}

func (b *FenceAdmissionBudget) expireIfDueLocked() bool {
	if b.expired {
		return true
	}
	if b.started.IsZero() || b.admitted || time.Now().Before(b.deadline) {
		return false
	}
	b.expired = true
	b.cancel()
	return true
}

// ClaimFenceLockTimeoutError identifies a lock_timeout (55P03) or deadlock
// (40P01) raised while acquiring the refinalize row-lock fence. It lets the
// transaction owner retry only this failure without retrying unrelated errors.
type ClaimFenceLockTimeoutError struct{ err error }

// Error returns the lock-fence failure description.
func (e *ClaimFenceLockTimeoutError) Error() string {
	return fmt.Sprintf("refinalize reducer claim fence: %v", e.err)
}

// Unwrap exposes the PostgreSQL error for SQLSTATE classification.
func (e *ClaimFenceLockTimeoutError) Unwrap() error { return e.err }

// AcquireReducerClaimFenceWithAdmission stops the admission budget after the
// row-lock + scope-advisory fence is held and returns the locked row count.
func AcquireReducerClaimFenceWithAdmission(
	ctx context.Context, q ClaimFenceQueryer, generations Generations, budget *FenceAdmissionBudget,
) (int64, error) {
	return acquireReducerClaimFence(ctx, q, generations, budget)
}

// AcquireReducerClaimFence closes the last-poll-to-commit window for new claims
// and expired workers attempting publication with transaction-scoped row locks
// and per-scope advisory locks. Each lock acquisition is bounded independently.
// It returns the locked non-terminal reducer work-item count.
func AcquireReducerClaimFence(
	ctx context.Context,
	q ClaimFenceQueryer,
	generations Generations,
) (int64, error) {
	return acquireReducerClaimFence(ctx, q, generations, nil)
}

// RefinalizeReducerClaimFenceQuery acquires ordered FOR NO KEY UPDATE row
// locks on all non-terminal reducer rows for the refinalized (scope_id,
// generation_id) pairs. Claim UPDATEs use FOR UPDATE SKIP LOCKED and skip
// these rows without blocking unrelated scopes, while claim-fenced
// relationship activation takes FOR UPDATE on the exact work item and
// serializes against FOR NO KEY UPDATE. Ordering by work_item_id COLLATE "C"
// keeps lock acquisition order deterministic across concurrent transactions.
const RefinalizeReducerClaimFenceQuery = `
SELECT count(*) FROM (
    SELECT 1 FROM fact_work_items AS w
    WHERE w.stage = 'reducer'
      AND w.status NOT IN ('succeeded', 'superseded')
      AND (w.scope_id, w.generation_id) IN (
          SELECT * FROM unnest($1::text[], $2::text[]) AS affected(scope_id, generation_id)
      )
    ORDER BY w.work_item_id COLLATE "C"
    FOR NO KEY UPDATE
) AS locked
`

func scanRefinalizeLockedWorkItemCount(
	ctx context.Context,
	q ClaimFenceQueryer,
	generations Generations,
) (int64, error) {
	fenceRows, err := q.QueryContext(ctx, RefinalizeReducerClaimFenceQuery, generations.Args()...)
	if err != nil {
		return 0, &ClaimFenceLockTimeoutError{err: err}
	}
	var lockedCount int64
	if !fenceRows.Next() {
		rowsErr := fenceRows.Err()
		_ = fenceRows.Close()
		if rowsErr != nil {
			return 0, &ClaimFenceLockTimeoutError{err: rowsErr}
		}
		return 0, fmt.Errorf("refinalize reducer claim fence: no locked row count returned")
	}
	if err := fenceRows.Scan(&lockedCount); err != nil {
		_ = fenceRows.Close()
		return 0, fmt.Errorf("refinalize reducer claim fence: scan locked row count: %w", err)
	}
	if err := fenceRows.Close(); err != nil {
		return 0, &ClaimFenceLockTimeoutError{err: err}
	}
	return lockedCount, nil
}

func acquireReducerClaimFence(
	ctx context.Context,
	q ClaimFenceQueryer,
	generations Generations,
	budget *FenceAdmissionBudget,
) (int64, error) {
	if generations.Len() == 0 {
		return 0, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT current_setting('lock_timeout')`)
	if err != nil {
		return 0, fmt.Errorf("refinalize reducer claim fence: read lock_timeout: %w", err)
	}
	if !rows.Next() {
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return 0, fmt.Errorf("refinalize reducer claim fence: read lock_timeout: %w", rowsErr)
		}
		return 0, fmt.Errorf("refinalize reducer claim fence: read lock_timeout: no setting returned")
	}
	var priorTimeout string
	if err := rows.Scan(&priorTimeout); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("refinalize reducer claim fence: scan lock_timeout: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("refinalize reducer claim fence: close lock_timeout read: %w", err)
	}
	if _, err := q.ExecContext(ctx, `SELECT set_config('lock_timeout', $1, true)`, RefinalizeClaimFenceLockTimeout.String()); err != nil {
		return 0, fmt.Errorf("refinalize reducer claim fence: set lock_timeout: %w", err)
	}
	if budget != nil {
		budget.start()
	}
	// Acquire fact_work_items row locks BEFORE the exclusive per-scope advisory
	// lock so lock order matches Ack->Enqueue (rows -> scope advisory lock),
	// then re-run the row-lock query to capture any row inserted in the gap.
	if _, err := scanRefinalizeLockedWorkItemCount(ctx, q, generations); err != nil {
		return 0, err
	}
	if err := lockstore.AcquireReducerWorkItemScopeFenceExclusiveLocks(ctx, q, generations.ScopeIDs); err != nil {
		return 0, &ClaimFenceLockTimeoutError{err: err}
	}
	lockedCount, err := scanRefinalizeLockedWorkItemCount(ctx, q, generations)
	if err != nil {
		return 0, err
	}
	if budget != nil {
		if err := budget.admit(); err != nil {
			return 0, err
		}
	}
	if _, err := q.ExecContext(ctx, `SELECT set_config('lock_timeout', $1, true)`, priorTimeout); err != nil {
		return 0, fmt.Errorf("refinalize reducer claim fence: restore lock_timeout: %w", err)
	}
	inflight, err := countInflightReducers(ctx, q, generations)
	if err != nil {
		return 0, fmt.Errorf("refinalize reducer claim fence recheck: %w", err)
	}
	if inflight == 0 {
		return lockedCount, nil
	}
	return 0, newInflightReducersError(ctx, q, generations, inflight, 0, 0)
}
