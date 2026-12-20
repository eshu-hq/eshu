// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ClaimReplayIdempotency atomically claims an idempotency key for a
// ledger-backed admin mutation. The admin_replay_requests primary key
// serializes concurrent duplicate delivery: the INSERT ... ON CONFLICT DO
// NOTHING returns created_at only to the request that wins the fresh claim.
// Losers read the existing row; when inProgressExpiry > 0 and the existing row
// is still in_progress with the same fingerprint and created_at < now -
// inProgressExpiry, ClaimReplayIdempotency attempts one atomic CAS reclaim so
// exactly one concurrent reclaimer takes ownership and losers re-read the
// updated row.
func (s *postgresStore) ClaimReplayIdempotency(
	ctx context.Context,
	key, fingerprint string,
	now time.Time,
	inProgressExpiry time.Duration,
) (admin.ReplayIdempotencyClaim, error) {
	nowUTC := now.UTC()
	claimedAt, claimed, err := claimReplayIdempotencyOn(ctx, s.database, key, fingerprint, nowUTC)
	if err != nil {
		return admin.ReplayIdempotencyClaim{}, err
	}
	if claimed {
		s.observeStrandedInProgress(ctx, nowUTC, inProgressExpiry)
		return admin.ReplayIdempotencyClaim{Claimed: true, ClaimedAt: claimedAt}, nil
	}

	existing, err := loadReplayIdempotency(ctx, s.database, key)
	if err != nil {
		return admin.ReplayIdempotencyClaim{}, err
	}

	if inProgressExpiry > 0 &&
		existing.Status == admin.ReplayRequestStatusInProgress &&
		existing.Fingerprint != "" &&
		existing.Fingerprint == fingerprint &&
		!existing.ClaimedAt.IsZero() &&
		existing.ClaimedAt.Before(nowUTC.Add(-inProgressExpiry)) {
		reclaimedAt, reclaimed, rerr := reclaimStaleReplayIdempotencyOn(
			ctx, s.database, key, fingerprint, nowUTC.Add(-inProgressExpiry), nowUTC,
		)
		if rerr != nil {
			return admin.ReplayIdempotencyClaim{}, rerr
		}
		if reclaimed {
			s.observeStrandedInProgress(ctx, nowUTC, inProgressExpiry)
			return admin.ReplayIdempotencyClaim{
				Claimed:   true,
				Reclaimed: true,
				ClaimedAt: reclaimedAt,
			}, nil
		}
		// Lost CAS race to a concurrent reclaimer or late completion: re-read
		// so the caller sees the fresh in_progress or completed state.
		existing, err = loadReplayIdempotency(ctx, s.database, key)
		if err != nil {
			return admin.ReplayIdempotencyClaim{}, err
		}
	}

	s.observeStrandedInProgress(ctx, nowUTC, inProgressExpiry)
	return existing, nil
}

func claimReplayIdempotencyOn(
	ctx context.Context,
	q db.Queryer,
	key, fingerprint string,
	now time.Time,
) (time.Time, bool, error) {
	const insert = `
INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (idempotency_key) DO NOTHING
RETURNING created_at
`
	insertRows, err := q.QueryContext(ctx, insert, key, fingerprint, admin.ReplayRequestStatusInProgress, now.UTC())
	if err != nil {
		return time.Time{}, false, fmt.Errorf("claim replay idempotency: %w", err)
	}
	var claimedAt time.Time
	claimed := insertRows.Next()
	if claimed {
		if serr := insertRows.Scan(&claimedAt); serr != nil {
			_ = insertRows.Close()
			return time.Time{}, false, fmt.Errorf("scan claimed replay idempotency: %w", serr)
		}
	}
	if cerr := insertRows.Err(); cerr != nil {
		_ = insertRows.Close()
		return time.Time{}, false, fmt.Errorf("claim replay idempotency: %w", cerr)
	}
	if cerr := insertRows.Close(); cerr != nil {
		return time.Time{}, false, fmt.Errorf("claim replay idempotency close: %w", cerr)
	}
	return claimedAt.UTC(), claimed, nil
}

func reclaimStaleReplayIdempotencyOn(
	ctx context.Context,
	q db.Queryer,
	key, fingerprint string,
	cutoff, now time.Time,
) (time.Time, bool, error) {
	const reclaim = `
UPDATE admin_replay_requests
SET created_at = $4,
    completed_at = NULL,
    replayed_count = 0,
    work_item_ids = '[]'::jsonb,
    reason_code = ''
WHERE idempotency_key = $1
  AND status = 'in_progress'
  AND request_fingerprint = $2
  AND created_at < $3
RETURNING created_at
`
	rows, err := q.QueryContext(ctx, reclaim, key, fingerprint, cutoff.UTC(), now.UTC())
	if err != nil {
		return time.Time{}, false, fmt.Errorf("reclaim stale replay idempotency: %w", err)
	}
	var reclaimedAt time.Time
	reclaimed := rows.Next()
	if reclaimed {
		if serr := rows.Scan(&reclaimedAt); serr != nil {
			_ = rows.Close()
			return time.Time{}, false, fmt.Errorf("scan reclaimed replay idempotency: %w", serr)
		}
	}
	if rerr := rows.Err(); rerr != nil {
		_ = rows.Close()
		return time.Time{}, false, fmt.Errorf("reclaim stale replay idempotency: %w", rerr)
	}
	if cerr := rows.Close(); cerr != nil {
		return time.Time{}, false, fmt.Errorf("reclaim stale replay idempotency close: %w", cerr)
	}
	return reclaimedAt.UTC(), reclaimed, nil
}

func loadReplayIdempotency(
	ctx context.Context,
	q db.Queryer,
	key string,
) (admin.ReplayIdempotencyClaim, error) {
	const selectExisting = `
SELECT request_fingerprint, status, replayed_count, work_item_ids, created_at
FROM admin_replay_requests
WHERE idempotency_key = $1
`
	rows, err := q.QueryContext(ctx, selectExisting, key)
	if err != nil {
		return admin.ReplayIdempotencyClaim{}, fmt.Errorf("load replay idempotency: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if rerr := rows.Err(); rerr != nil {
			return admin.ReplayIdempotencyClaim{}, fmt.Errorf("load replay idempotency: %w", rerr)
		}
		// The row vanished between the conflicting INSERT and this SELECT
		// (e.g. a concurrent prune). Treat it as not claimed without a prior
		// outcome so the caller fails closed rather than double-replaying.
		return admin.ReplayIdempotencyClaim{}, nil
	}

	var fingerprintOut, status string
	var count int
	var idsJSON []byte
	var createdAt time.Time
	if err := rows.Scan(&fingerprintOut, &status, &count, &idsJSON, &createdAt); err != nil {
		return admin.ReplayIdempotencyClaim{}, fmt.Errorf("scan replay idempotency: %w", err)
	}
	var ids []string
	if len(idsJSON) > 0 {
		if err := json.Unmarshal(idsJSON, &ids); err != nil {
			return admin.ReplayIdempotencyClaim{}, fmt.Errorf("decode replay idempotency ids: %w", err)
		}
	}
	return admin.ReplayIdempotencyClaim{
		Claimed:       false,
		ClaimedAt:     createdAt.UTC(),
		Status:        status,
		Fingerprint:   fingerprintOut,
		ReplayedCount: count,
		WorkItemIDs:   ids,
	}, nil
}

// observeStrandedInProgress updates the opportunistic stranded-claims gauge
// using the existing admin_replay_requests_status_idx (status, created_at DESC)
// index. It is strictly best-effort and never fails a claim.
func (s *postgresStore) observeStrandedInProgress(ctx context.Context, now time.Time, inProgressExpiry time.Duration) {
	if s.instruments == nil || s.instruments.AdminReplayLedgerStrandedInProgress == nil || inProgressExpiry <= 0 {
		return
	}
	const countStranded = `
SELECT COUNT(*)
FROM admin_replay_requests
WHERE status = $1
  AND created_at < $2
`
	rows, err := s.database.QueryContext(ctx, countStranded, admin.ReplayRequestStatusInProgress, now.UTC().Add(-inProgressExpiry))
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return
	}
	var count int64
	if err := rows.Scan(&count); err != nil {
		return
	}
	if err := rows.Err(); err != nil {
		return
	}
	s.instruments.RecordAdminReplayLedgerStrandedInProgress(ctx, count)
}

// CompleteReplayIdempotency records the outcome of a claimed mutation so a
// later duplicate request with the same key returns the same result without
// re-running the mutation. It fences on status = 'in_progress' AND created_at =
// claimedAt and requires RowsAffected() == 1, returning
// admin.ErrReplayIdempotencyClaimLost if zero rows matched so a stale dead
// owner's late finalize can never overwrite a reclaimed row or silently no-op.
func (s *postgresStore) CompleteReplayIdempotency(
	ctx context.Context,
	key string,
	claimedAt time.Time,
	count int,
	workItemIDs []string,
	now time.Time,
) error {
	ids := workItemIDs
	if ids == nil {
		ids = []string{}
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("encode replay idempotency ids: %w", err)
	}
	const update = `
UPDATE admin_replay_requests
SET status = $2,
    replayed_count = $3,
    work_item_ids = $4,
    completed_at = $5
WHERE idempotency_key = $1
  AND status = $6
  AND created_at = $7
`
	res, err := s.database.ExecContext(
		ctx,
		update,
		key,
		admin.ReplayRequestStatusCompleted,
		count,
		encoded,
		now.UTC(),
		admin.ReplayRequestStatusInProgress,
		claimedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("complete replay idempotency: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("complete replay idempotency rows affected: %w", err)
	}
	if affected != 1 {
		return fmt.Errorf("complete replay idempotency: %w", admin.ErrReplayIdempotencyClaimLost)
	}
	return nil
}
