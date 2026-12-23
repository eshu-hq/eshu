// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// defaultSharedIntentDeleteBatch bounds one 2b delete statement when the
// caller does not pick a chunk size.
const defaultSharedIntentDeleteBatch = 10_000

const advancePhaseSQL = `UPDATE repository_retirements
		SET phase = $5, updated_at = NOW()
		WHERE ` + leaseGuard + ` AND phase = $4
		RETURNING retirement_id`

const phaseLeaseProbeSQL = `SELECT phase FROM repository_retirements
		WHERE ` + leaseGuard

// AdvancePhase moves the tombstone from expectedPhase to nextPhase while
// the lease holds. A stored phase that differs reports ErrPhaseMismatch;
// a lease that no longer holds reports ErrLeaseLost. The distinguishing
// probe runs only after the advance matched zero rows, so the success
// path is one statement.
func (s Store) AdvancePhase(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPhase, nextPhase string) error {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	if strings.TrimSpace(expectedPhase) == "" {
		return fmt.Errorf("retirement advance phase %s: empty expected phase", retirementID)
	}
	if strings.TrimSpace(nextPhase) == "" {
		return fmt.Errorf("retirement advance phase %s: empty next phase", retirementID)
	}
	affected, err := s.execCount(ctx, advancePhaseSQL, retirementID, leaseOwner, leaseEpoch, expectedPhase, nextPhase)
	if err != nil {
		return fmt.Errorf("retirement advance phase %s: %w", retirementID, err)
	}
	if affected == 1 {
		return nil
	}
	rows, err := s.database.QueryContext(ctx, phaseLeaseProbeSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return fmt.Errorf("retirement advance phase probe %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("retirement advance phase %s from %q to %q: %w", retirementID, expectedPhase, nextPhase, ErrPhaseMismatch)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("retirement advance phase probe %s: %w", retirementID, err)
	}
	return fmt.Errorf("retirement advance phase %s: %w", retirementID, ErrLeaseLost)
}

const stampIntentBarrierSQL = `UPDATE repository_retirements
		SET intent_barrier_at = clock_timestamp(), updated_at = clock_timestamp()
		WHERE ` + leaseGuard + `
		RETURNING intent_barrier_at`

// StampIntentBarrier stamps intent_barrier_at under the lease and returns
// the stamped barrier. A lost lease reports ErrLeaseLost and stamps
// nothing, so a stale owner can never move another owner's barrier.
func (s Store) StampIntentBarrier(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64) (time.Time, error) {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return time.Time{}, err
	}
	rows, err := s.database.QueryContext(ctx, stampIntentBarrierSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return time.Time{}, fmt.Errorf("retirement stamp barrier %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return time.Time{}, fmt.Errorf("retirement stamp barrier %s: %w", retirementID, err)
		}
		return time.Time{}, fmt.Errorf("retirement stamp barrier %s: %w", retirementID, ErrLeaseLost)
	}
	var stamped sql.NullTime
	if err := rows.Scan(&stamped); err != nil {
		return time.Time{}, fmt.Errorf("retirement stamp barrier scan %s: %w", retirementID, err)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, fmt.Errorf("retirement stamp barrier rows %s: %w", retirementID, err)
	}
	return stamped.Time.UTC(), nil
}

const deleteSharedIntentsSQL = `WITH lease AS (
		SELECT retirement_id FROM repository_retirements
		WHERE ` + leaseGuard + `
		FOR UPDATE
	),
	doomed AS (
		SELECT i.intent_id FROM shared_projection_intents AS i
		WHERE (i.repository_id = $4 OR i.scope_id = ANY($5))
		  AND EXISTS (SELECT 1 FROM lease)
		LIMIT $6
	),
	deleted AS (
		DELETE FROM shared_projection_intents AS t
		USING doomed AS d
		WHERE t.intent_id = d.intent_id
		RETURNING 1
	),
	counts AS (
		SELECT count(*)::bigint AS n FROM deleted
	),
	bumped AS (
		UPDATE repository_retirements AS r
		SET rows_deleted = jsonb_set(
			COALESCE(r.rows_deleted, '{}'::jsonb), ARRAY['shared_projection_intents'],
			to_jsonb(COALESCE((r.rows_deleted->>'shared_projection_intents')::bigint, 0) + (SELECT n FROM counts)), true),
		    updated_at = NOW()
		FROM lease
		WHERE r.retirement_id = lease.retirement_id
		  AND (SELECT n FROM counts) > 0
		RETURNING r.retirement_id
	)
	SELECT (SELECT n FROM counts) AS deleted_count, EXISTS (SELECT 1 FROM lease) AS lease_held`

const deleteUnroutableIntentsSQL = `WITH lease AS (
		SELECT retirement_id FROM repository_retirements
		WHERE ` + leaseGuard + `
		FOR UPDATE
	),
	doomed AS (
		SELECT i.intent_id FROM shared_projection_unroutable_intents AS i
		WHERE (i.repository_id = $4 OR i.scope_id = ANY($5))
		  AND EXISTS (SELECT 1 FROM lease)
		LIMIT $6
	),
	deleted AS (
		DELETE FROM shared_projection_unroutable_intents AS t
		USING doomed AS d
		WHERE t.intent_id = d.intent_id
		RETURNING 1
	),
	counts AS (
		SELECT count(*)::bigint AS n FROM deleted
	),
	bumped AS (
		UPDATE repository_retirements AS r
		SET rows_deleted = jsonb_set(
			COALESCE(r.rows_deleted, '{}'::jsonb), ARRAY['shared_projection_unroutable_intents'],
			to_jsonb(COALESCE((r.rows_deleted->>'shared_projection_unroutable_intents')::bigint, 0) + (SELECT n FROM counts)), true),
		    updated_at = NOW()
		FROM lease
		WHERE r.retirement_id = lease.retirement_id
		  AND (SELECT n FROM counts) > 0
		RETURNING r.retirement_id
	)
	SELECT (SELECT n FROM counts) AS deleted_count, EXISTS (SELECT 1 FROM lease) AS lease_held`

// DeleteSharedIntentsBatch deletes at most limit shared intents and at
// most limit unroutable intents for the retired repository or its captured
// scopes (step 2b) while the caller's lease still holds, atomically
// adding each table's deleted row count to repository_retirements.rows_deleted
// in the same statement and returning both counts. Locking the tombstone
// row FOR UPDATE inside each statement prevents a stalled runner from
// deleting fresh intents of a re-admitted repository or leaving a
// committed chunk uncounted on a mid-loop error. A lost lease reports
// ErrLeaseLost and deletes nothing. A blank lease owner, retirement id,
// repo id, or scope id fails closed: the predicate must never widen to
// rows outside the retired repository. A non-positive limit takes the
// 10,000-row default chunk.
func (s Store) DeleteSharedIntentsBatch(
	ctx context.Context,
	retirementID, leaseOwner string,
	leaseEpoch int64,
	repoID string,
	scopeIDs []string,
	limit int,
) (sharedDeleted, unroutableDeleted int64, err error) {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return 0, 0, err
	}
	if strings.TrimSpace(repoID) == "" {
		return 0, 0, fmt.Errorf("retirement delete shared intents: empty repository id")
	}
	cleaned := make([]string, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		trimmed := strings.TrimSpace(scopeID)
		if trimmed == "" {
			return 0, 0, fmt.Errorf("retirement delete shared intents: empty scope id")
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return 0, 0, fmt.Errorf("retirement delete shared intents: empty scope ids")
	}
	if limit <= 0 {
		limit = defaultSharedIntentDeleteBatch
	}
	shared, err := s.queryDeleteCount(ctx, deleteSharedIntentsSQL, retirementID, leaseOwner, leaseEpoch, repoID, cleaned, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("retirement delete shared intents for %s: %w", repoID, err)
	}
	unroutable, err := s.queryDeleteCount(ctx, deleteUnroutableIntentsSQL, retirementID, leaseOwner, leaseEpoch, repoID, cleaned, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("retirement delete unroutable intents for %s: %w", repoID, err)
	}
	return shared, unroutable, nil
}

// queryDeleteCount runs one lease-locked chunked delete+ledger statement
// and reports the deleted row count, or ErrLeaseLost when the lease row
// did not match.
func (s Store) queryDeleteCount(ctx context.Context, query string, args ...any) (int64, error) {
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, ErrLeaseLost
	}
	var deleted int64
	var leaseHeld bool
	if err := rows.Scan(&deleted, &leaseHeld); err != nil {
		return 0, fmt.Errorf("scan delete count: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if !leaseHeld {
		return 0, ErrLeaseLost
	}
	return deleted, nil
}
