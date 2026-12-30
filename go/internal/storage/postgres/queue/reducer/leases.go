// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Reducer queue lease helpers: terminal match-count scan, main-table live-lease
// conflict classification and observability, and heartbeat statement.
//
// #12918 PR 2 retired all Go dual-writes to fact_work_item_leases and PR 3
// (migration 529) dropped the table; admission fences solely on
// fact_work_items and fact_work_items_reducer_live_lease_uniq.

// QueryTerminalMatchCount runs a terminal reducer statement (a WITH
// done/marked chain ending in SELECT (SELECT count(*) FROM ...)) and reports
// the main-table match count. The implementation lives in pgshared so the
// retirement store and reducer queue subpackages share it without importing
// each other.
var QueryTerminalMatchCount = pgshared.QueryTerminalMatchCount

// FailOutcome is the post-update truth of a fail UPDATE (#11159): how many
// rows the lease fence matched, and the status and replay flag the row
// carries after the UPDATE (and the 093 trigger) ran. matched is 1 on a live
// claim and 0 on a lost one; postStatus is pending only when a flagged row
// failed safe and reopened at fail time; postFlag is true only when a
// flagged row failed unsafe and kept its replay debt.
type FailOutcome struct {
	Matched    int64
	PostStatus string
	PostFlag   bool
}

// QueryFailOutcome runs a fail statement (a WITH done chain ending in the
// matched/post_status/post_flag SELECT) and reports the post-update truth.
// The query COALESCEs the post columns, so an unmatched fence scans the zero
// outcome and the caller rejects the claim exactly as before.
func QueryFailOutcome(
	ctx context.Context,
	database db.ExecQueryer,
	op string,
	query string,
	args ...any,
) (FailOutcome, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return FailOutcome{}, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var outcome FailOutcome
	if rows.Next() {
		if err := rows.Scan(&outcome.Matched, &outcome.PostStatus, &outcome.PostFlag); err != nil {
			return FailOutcome{}, fmt.Errorf("%s: scan fail outcome: %w", op, err)
		}
	}
	if err := rows.Err(); err != nil {
		return FailOutcome{}, fmt.Errorf("%s: %w", op, err)
	}
	return outcome, nil
}

// ReducerLiveLeaseConflictConstraint reports whether err is the unique-index
// violation that fences a second concurrent live lease on a conflict key
// (#4137, completing #3558): "main" for the main-table live-lease fence
// (fact_work_items_reducer_live_lease_uniq). The constraint name is matched
// explicitly so an unrelated unique violation is never swallowed.
func ReducerLiveLeaseConflictConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return "", false
	}
	if pgErr.ConstraintName == ReducerLiveLeaseUniqueConstraint {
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
	constraint, ok := ReducerLiveLeaseConflictConstraint(err)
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

// HeartbeatReducerWorkQuery extends the hold on one claimed reducer work item
// directly on fact_work_items (#12918 PR 2 retired the lease-mirror dual-write).
// RowsAffected is 1 iff the fence (work_item_id, stage, lease_owner, status,
// unexpired claim_until, last_attempt_at) matched.
const HeartbeatReducerWorkQuery = `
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
