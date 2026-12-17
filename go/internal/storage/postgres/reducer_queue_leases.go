// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Reducer queue lease helpers: terminal match-count scan, main-table live-lease
// conflict classification and observability, and heartbeat statement.
//
// #12918 PR 2 retired all Go dual-writes to fact_work_item_leases (no remaining
// admission/fencing readers; admission fences on fact_work_items and
// fact_work_items_reducer_live_lease_uniq). Retention row-count and retirement
// census probes remain alongside the table until PR 3 drops it post-rollout.

// queryTerminalMatchCount runs a terminal reducer statement (a WITH
// done/marked chain ending in SELECT (SELECT count(*) FROM ...)) and reports
// the main-table match count.
func queryTerminalMatchCount(
	ctx context.Context,
	database db.ExecQueryer,
	op string,
	query string,
	args ...any,
) (int64, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var matched int64
	if rows.Next() {
		if err := rows.Scan(&matched); err != nil {
			return 0, fmt.Errorf("%s: scan match count: %w", op, err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return matched, nil
}

// reducerLiveLeaseConflictConstraint reports whether err is the unique-index
// violation that fences a second concurrent live lease on a conflict key
// (#4137, completing #3558): "main" for the main-table live-lease fence
// (fact_work_items_reducer_live_lease_uniq). The constraint name is matched
// explicitly so an unrelated unique violation is never swallowed.
func reducerLiveLeaseConflictConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return "", false
	}
	if pgErr.ConstraintName == reducerLiveLeaseUniqueConstraint {
		return telemetry.LiveLeaseConflictConstraintMain, true
	}
	return "", false
}

// noteReducerLiveLeaseConflict records one claim deferred by a live lease
// conflict (#11081 AC2): the conflict counter (closed claim_mode +
// constraint labels, nil-safe) and one Warn line through the queue's logger
// (slog.Default fallback). Only the queue's own owner travels in the log;
// conflict keys, scopes, and work item ids stay out of the labels and attrs.
func (q ReducerQueue) noteReducerLiveLeaseConflict(ctx context.Context, claimMode string, err error) {
	constraint, ok := reducerLiveLeaseConflictConstraint(err)
	if !ok {
		return
	}
	if q.Instruments != nil && q.Instruments.ReducerClaimLiveLeaseConflicts != nil {
		q.Instruments.ReducerClaimLiveLeaseConflicts.Add(ctx, 1,
			metric.WithAttributes(
				telemetry.AttrClaimMode(claimMode),
				telemetry.AttrConstraint(constraint),
			))
	}
	logger := q.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "reducer claim deferred by live lease conflict",
		slog.String("claim_mode", claimMode),
		slog.String("constraint", constraint),
		slog.String("lease_owner", q.LeaseOwner),
		slog.String("error", err.Error()),
	)
}

// heartbeatReducerWorkQuery extends the hold on one claimed reducer work item
// directly on fact_work_items (#12918 PR 2 retired the lease-mirror dual-write).
// RowsAffected is 1 iff the fence (work_item_id, stage, lease_owner, status,
// unexpired claim_until, last_attempt_at) matched.
const heartbeatReducerWorkQuery = `
UPDATE fact_work_items
SET claim_until = $1,
    updated_at = $2
WHERE work_item_id = $3
  AND stage = 'reducer'
  AND lease_owner = $4
  AND status IN ('claimed', 'running')
  AND claim_until > clock_timestamp()
  AND last_attempt_at = $5
`
