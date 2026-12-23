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

const deleteSharedIntentsSQL = `WITH doomed AS (
		SELECT intent_id FROM shared_projection_intents
		WHERE (repository_id = $4 OR scope_id = ANY($5))
		  AND EXISTS (SELECT 1 FROM repository_retirements WHERE ` + leaseGuard + `)
		LIMIT $6
	)
	DELETE FROM shared_projection_intents AS t
	USING doomed AS d
	WHERE t.intent_id = d.intent_id`

const deleteUnroutableIntentsSQL = `WITH doomed AS (
		SELECT intent_id FROM shared_projection_unroutable_intents
		WHERE (repository_id = $4 OR scope_id = ANY($5))
		  AND EXISTS (SELECT 1 FROM repository_retirements WHERE ` + leaseGuard + `)
		LIMIT $6
	)
	DELETE FROM shared_projection_unroutable_intents AS t
	USING doomed AS d
	WHERE t.intent_id = d.intent_id`

// DeleteSharedIntentsBatch deletes at most limit shared intents and at
// most limit unroutable intents for the retired repository or its captured
// scopes (step 2b) while the caller's lease still holds, returning both
// counts. The EXISTS lease guard prevents a stalled runner from deleting
// fresh intents of a re-admitted repository after lease takeover. The
// caller loops until both counts are zero. A blank lease owner, retirement
// id, repo id, or scope id fails closed: the predicate must never widen to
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
	shared, err := s.execDelete(ctx, deleteSharedIntentsSQL, retirementID, leaseOwner, leaseEpoch, repoID, cleaned, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("retirement delete shared intents for %s: %w", repoID, err)
	}
	unroutable, err := s.execDelete(ctx, deleteUnroutableIntentsSQL, retirementID, leaseOwner, leaseEpoch, repoID, cleaned, limit)
	if err != nil {
		return 0, 0, fmt.Errorf("retirement delete unroutable intents for %s: %w", repoID, err)
	}
	return shared, unroutable, nil
}

// execDelete runs one chunked delete and reports its deleted row count.
func (s Store) execDelete(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := s.database.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	return affected, nil
}

const addRowsDeletedSQL = `UPDATE repository_retirements
		SET rows_deleted = jsonb_set(
			COALESCE(rows_deleted, '{}'::jsonb), ARRAY[$4],
			to_jsonb(COALESCE((rows_deleted->>$4)::bigint, 0) + $5), true),
		    updated_at = NOW()
		WHERE ` + leaseGuard + `
		RETURNING retirement_id`

// AddRowsDeleted additively records delta deleted rows for table in the
// tombstone's rows_deleted ledger under the lease, so the chunked 2b
// deletes stay accounted after their tables read zero at purge time. A
// non-positive delta writes nothing and returns nil.
func (s Store) AddRowsDeleted(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, table string, delta int64) error {
	if delta <= 0 {
		return nil
	}
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	if strings.TrimSpace(table) == "" {
		return fmt.Errorf("retirement rows deleted %s: empty table", retirementID)
	}
	affected, err := s.execCount(ctx, addRowsDeletedSQL, retirementID, leaseOwner, leaseEpoch, table, delta)
	if err != nil {
		return fmt.Errorf("retirement rows deleted %s: %w", retirementID, err)
	}
	if affected != 1 {
		return fmt.Errorf("retirement rows deleted %s: %w", retirementID, ErrLeaseLost)
	}
	return nil
}
