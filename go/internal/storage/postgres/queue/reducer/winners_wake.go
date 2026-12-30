// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The winners-watermark wake (#10876): the advisory waits the winners
// maintainer's watermark-advance save reopens in-transaction, and the
// contention contract around that wake.

// WakeWinnersWatermarkQuery reopens winners-watermark waits whose enqueue
// time the new watermark passed. A range reopen, not an equality lookup:
// every advisory wait older than the rebuild wakes together. $1 is the wake
// timestamp (visible_at, updated_at), $2 the new watermark.
//
// The SET list deliberately diverges from waitingWakeReopenSetClause in one
// load-bearing way: reopened_at is the covering watermark ($2), not the wake
// wall time ($1). The claim read derives the handler's bound from
// COALESCE(reopened_at, created_at), so a woken row whose cycle start is the
// wake time always sits epsilon past the stamp that woke it and re-parks on
// the next claim: wake, reclaim, re-park, forever (#10876). With the bound
// aligned to the covering stamp the next claim's recheck passes at once, and
// a retouch still moves the bound first (retouch writes reopened_at itself),
// so the later-commit invariant is unchanged.
const WakeWinnersWatermarkQuery = `
WITH due AS (
    SELECT work_item_id FROM reducer_waiting_items
    WHERE waits_for_kind = 'winners_watermark'
      AND (waits_for_key->>'enqueued_at')::timestamptz <= $2::timestamptz
    ORDER BY work_item_id COLLATE "C"
    FOR UPDATE
),
reopened AS (
    UPDATE fact_work_items AS work
    SET status = 'retrying',
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = $1,
        next_attempt_at = NULL,
        updated_at = $1,
        reopened_at = $2::timestamptz,
        last_requeue_reason = 'waiting_wake'
    FROM due
    WHERE work.work_item_id = due.work_item_id
      AND work.stage = 'reducer'
      AND work.status = 'retrying'
    RETURNING work.work_item_id
),
cleared AS (
    DELETE FROM reducer_waiting_items AS wait
    USING reopened
    WHERE wait.work_item_id = reopened.work_item_id
      AND wait.waits_for_kind = 'winners_watermark'
    RETURNING 1
)
SELECT (SELECT count(*) FROM reopened), (SELECT count(*) FROM cleared)
`

// WinnersWakeContentionError is the pgshared contention error under its
// historical root name.
type WinnersWakeContentionError = pgshared.WinnersWakeContentionError

// WakeWinnersWatermark reopens every winners wait the rebuild's watermark
// passed. The waiting set is narrow (advisory only) and the maintainer
// commits on a 30-second cadence, so the coarse range scan stays inside the
// provider transaction within the measured ~16ms budget (theory proof a).
func WakeWinnersWatermark(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	site string,
	watermark time.Time,
	now time.Time,
) (int64, error) {
	var reopenedCount, clearedCount int64
	if err := querySingleRow(ctx, database, WakeWinnersWatermarkQuery,
		[]any{now, watermark}, &reopenedCount, &clearedCount); err != nil {
		recordWaitingWake(ctx, instruments, site, telemetry.WaitingWakeOutcomeError)
		return 0, fmt.Errorf("wake winners waiting items: %w", err)
	}
	outcome := telemetry.WaitingWakeOutcomeNoop
	if reopenedCount > 0 {
		outcome = telemetry.WaitingWakeOutcomeReopened
	}
	recordWaitingWake(ctx, instruments, site, outcome)
	// #11615, #11624: same deferral as WakeWaitingByKey: the reopened count is
	// the transitioned count, emitted at the owning transaction's commit.
	pgshared.RecordWaitingWakeRequeue(ctx, instruments, reopenedCount)
	return reopenedCount, nil
}

// recordWaitingWake counts one waiting-wake statement on
// eshu_dp_reducer_waiting_wake_total by site and outcome. Nil instruments are
// a no-op.
func recordWaitingWake(ctx context.Context, instruments *telemetry.Instruments, site, outcome string) {
	if instruments == nil || instruments.ReducerWaitingWake == nil {
		return
	}
	instruments.ReducerWaitingWake.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrWaitingWakeSite(site),
		telemetry.AttrOutcome(outcome),
	))
}
