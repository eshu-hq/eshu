// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultPendingRepoReopenClaimLimit bounds one ClaimDuePendingRepoReopens
// pass when the caller passes a non-positive limit, so a misconfigured
// caller still gets a bounded claim instead of an unbounded one or a
// Postgres error from `LIMIT 0`/negative.
const DefaultPendingRepoReopenClaimLimit = 100

// PendingRepoReopen names one claimed config_state_drift_repo_reopen_pending
// row (migration 535, #12248 Wave 2A): a repository scope whose
// TriggerConfigStateDriftForRepository call failed and whose reopen the
// catch-up sweep must retry.
type PendingRepoReopen struct {
	ScopeID      string
	GenerationID string
	AttemptCount int
}

// Queries backing the durable pending-marker store for failed
// KindRepository config_state_drift reopen triggers (#12248 Wave 2A).
var (
	// RecordPendingRepoReopenQuery upserts one pending marker keyed by
	// scope_id, fenced on ingestion_scopes.active_generation_id = $2 so a
	// late trigger failure for a superseded generation can neither plant a
	// stale marker nor overwrite a newer active generation's pending marker.
	// A newer active generation replaces an older one and resets the backoff
	// clock (attempt_count 0, next_retry_at NOW()) so the fresh failure is
	// retried promptly; a same-generation re-record keeps the in-flight
	// backoff and only refreshes last_error, so a second Ack failure cannot
	// defeat the claim step's backoff.
	RecordPendingRepoReopenQuery = `
INSERT INTO config_state_drift_repo_reopen_pending (
    scope_id,
    generation_id,
    attempt_count,
    next_retry_at,
    last_error,
    created_at,
    updated_at
)
SELECT $1, $2, 0, NOW(), $3, NOW(), NOW()
WHERE EXISTS (
    SELECT 1
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = $1
      AND scope.active_generation_id = $2
)
ON CONFLICT (scope_id) DO UPDATE
SET generation_id = EXCLUDED.generation_id,
    attempt_count = CASE
        WHEN config_state_drift_repo_reopen_pending.generation_id IS DISTINCT FROM EXCLUDED.generation_id THEN 0
        ELSE config_state_drift_repo_reopen_pending.attempt_count
    END,
    next_retry_at = CASE
        WHEN config_state_drift_repo_reopen_pending.generation_id IS DISTINCT FROM EXCLUDED.generation_id THEN NOW()
        ELSE config_state_drift_repo_reopen_pending.next_retry_at
    END,
    last_error = EXCLUDED.last_error,
    updated_at = NOW()
WHERE EXISTS (
    SELECT 1
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = EXCLUDED.scope_id
      AND scope.active_generation_id = EXCLUDED.generation_id
)
`
	// ClaimDuePendingRepoReopensQuery claims up to $1 due pending markers
	// in ONE short UPDATE...RETURNING statement: the inner SELECT locks
	// due rows oldest-first with FOR UPDATE SKIP LOCKED (concurrent
	// sweepers claim disjoint sets without blocking), and the outer
	// UPDATE stamps each claimed row's next backed-off retry before
	// returning it. No row lock is held across the trigger retry itself,
	// which runs after this statement returns. Backoff doubles per
	// attempt from 15 seconds (2^attempt_count, exponent capped at 10)
	// and is hard-capped at 30 minutes, so rows are never dropped
	// silently and a persistently failing repository retries at most
	// twice an hour.
	ClaimDuePendingRepoReopensQuery = `
UPDATE config_state_drift_repo_reopen_pending AS pending
SET next_retry_at = NOW() + LEAST(POWER(2, LEAST(pending.attempt_count, 10)) * INTERVAL '15 seconds', INTERVAL '30 minutes'),
    attempt_count = pending.attempt_count + 1,
    updated_at = NOW()
WHERE pending.scope_id IN (
    SELECT scope_id
    FROM config_state_drift_repo_reopen_pending
    WHERE next_retry_at <= NOW()
    ORDER BY next_retry_at, scope_id
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)
RETURNING pending.scope_id, pending.generation_id, pending.attempt_count
`
	// ClearPendingRepoReopenQuery deletes one pending marker fenced on
	// (scope_id, generation_id): an older generation's retry success must
	// never clear a newer generation's pending row.
	ClearPendingRepoReopenQuery = `
DELETE FROM config_state_drift_repo_reopen_pending
WHERE scope_id = $1
  AND generation_id = $2
`
	// UpdatePendingRepoReopenErrorQuery refreshes last_error on the exact
	// (scope_id, generation_id) row after a claimed retry still fails. It
	// deliberately leaves next_retry_at and attempt_count alone: the claim
	// step already stamped the next backed-off retry.
	UpdatePendingRepoReopenErrorQuery = `
UPDATE config_state_drift_repo_reopen_pending
SET last_error = $3,
    updated_at = NOW()
WHERE scope_id = $1
  AND generation_id = $2
`
)

// RecordPendingRepoReopen durably records that trigger cause failed for
// (scopeID, generationID), upserting the scope's pending marker row. Empty
// scope or generation IDs fail closed before any SQL runs: a poison marker
// no generation fence could clear must never be planted.
func RecordPendingRepoReopen(ctx context.Context, q db.ExecQueryer, scopeID, generationID, cause string) error {
	if q == nil {
		return fmt.Errorf("record pending config_state_drift repo reopen: database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return fmt.Errorf("record pending config_state_drift repo reopen: scope_id and generation_id are required")
	}
	if _, err := q.ExecContext(ctx, RecordPendingRepoReopenQuery, scopeID, generationID, cause); err != nil {
		return fmt.Errorf("record pending config_state_drift repo reopen for %q: %w", scopeID, err)
	}
	return nil
}

// ClaimDuePendingRepoReopens claims up to limit due pending markers,
// oldest-first, stamping each claimed row's next backed-off retry in the
// same statement. A non-positive limit falls back to
// DefaultPendingRepoReopenClaimLimit.
func ClaimDuePendingRepoReopens(ctx context.Context, q db.ExecQueryer, limit int) ([]PendingRepoReopen, error) {
	if q == nil {
		return nil, fmt.Errorf("claim due pending config_state_drift repo reopens: database is required")
	}
	if limit <= 0 {
		limit = DefaultPendingRepoReopenClaimLimit
	}
	rows, err := q.QueryContext(ctx, ClaimDuePendingRepoReopensQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("claim due pending config_state_drift repo reopens: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var claimed []PendingRepoReopen
	for rows.Next() {
		var pending PendingRepoReopen
		if err := rows.Scan(&pending.ScopeID, &pending.GenerationID, &pending.AttemptCount); err != nil {
			return nil, fmt.Errorf("scan claimed pending config_state_drift repo reopen: %w", err)
		}
		claimed = append(claimed, pending)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed pending config_state_drift repo reopens: %w", err)
	}
	return claimed, nil
}

// ClearPendingRepoReopen deletes the pending marker for (scopeID,
// generationID). The generation fence keeps an older generation's retry
// success from clearing a newer generation's pending row; clearing a row
// that was already cleared or superseded is a safe no-op.
func ClearPendingRepoReopen(ctx context.Context, q db.ExecQueryer, scopeID, generationID string) error {
	if q == nil {
		return fmt.Errorf("clear pending config_state_drift repo reopen: database is required")
	}
	if _, err := q.ExecContext(ctx, ClearPendingRepoReopenQuery, scopeID, generationID); err != nil {
		return fmt.Errorf("clear pending config_state_drift repo reopen for %q: %w", scopeID, err)
	}
	return nil
}

// UpdatePendingRepoReopenError records errText as the last failure of the
// (scopeID, generationID) pending marker after a claimed retry still fails.
// The row keeps the backed-off next_retry_at the claim step stamped, so the
// next sweep retries it on schedule.
func UpdatePendingRepoReopenError(ctx context.Context, q db.ExecQueryer, scopeID, generationID, errText string) error {
	if q == nil {
		return fmt.Errorf("update pending config_state_drift repo reopen error: database is required")
	}
	if _, err := q.ExecContext(ctx, UpdatePendingRepoReopenErrorQuery, scopeID, generationID, errText); err != nil {
		return fmt.Errorf("update pending config_state_drift repo reopen error for %q: %w", scopeID, err)
	}
	return nil
}
