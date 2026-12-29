// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The winners-watermark wake (#10876): the advisory waits the winners
// maintainer's watermark-advance save reopens in-transaction, and the
// contention contract around that wake.

// wakeWinnersWatermarkQuery reopens winners-watermark waits whose enqueue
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
const wakeWinnersWatermarkQuery = `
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

// The contention type, its classifier, and the lock-timeout constants live
// in internal/pgshared (Wave 1A-0, #13538) so the supply lane can classify
// wake failures without importing this queue-side file — the supply ->
// reducer_waiting edge the blueprint flags as the cycle to break. Root
// callers keep the historical names through these aliases until their own
// lane repoints them. deferWakeRequeues and the wake statements stay here:
// their flush/emit call sites live in files an active sibling branch owns,
// so they move with the queue lane.
const (
	defaultWinnersWakeLockTimeout = pgshared.DefaultWinnersWakeLockTimeout
	winnersWakeLockTimeoutSQL     = pgshared.WinnersWakeLockTimeoutSQL
)

// WinnersWakeContentionError is the pgshared contention error under its
// historical root name.
type WinnersWakeContentionError = pgshared.WinnersWakeContentionError

var classifyWinnersWakeError = pgshared.ClassifyWinnersWakeError

// wakeWinnersWatermark reopens every winners wait the rebuild's watermark
// passed. The waiting set is narrow (advisory only) and the maintainer
// commits on a 30-second cadence, so the coarse range scan stays inside the
// provider transaction within the measured ~16ms budget (theory proof a).
func wakeWinnersWatermark(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	site string,
	watermark time.Time,
	now time.Time,
) (int64, error) {
	var reopenedCount, clearedCount int64
	if err := querySingleRow(ctx, database, wakeWinnersWatermarkQuery,
		[]any{now, watermark}, &reopenedCount, &clearedCount); err != nil {
		recordWaitingWake(ctx, instruments, site, telemetry.WaitingWakeOutcomeError)
		return 0, fmt.Errorf("wake winners waiting items: %w", err)
	}
	outcome := telemetry.WaitingWakeOutcomeNoop
	if reopenedCount > 0 {
		outcome = telemetry.WaitingWakeOutcomeReopened
	}
	recordWaitingWake(ctx, instruments, site, outcome)
	// #11615, #11624: same deferral as wakeWaitingByKey: the reopened count is
	// the transitioned count, emitted at the owning transaction's commit.
	recordWaitingWakeRequeue(ctx, instruments, reopenedCount)
	return reopenedCount, nil
}

// WinnersPostCommitWakeTimeout bounds the detached post-commit re-wake after a
// winners watermark transaction commits (#11250), matching
// AckPostCommitWakeTimeout and PostCommitExactPhaseWakeTimeout.
const WinnersPostCommitWakeTimeout = 5 * time.Second

// wakeWinnersWaitsAfterCommit re-runs the winners-watermark wake on the pool
// after a keyed, sharded, or full winners resweep transaction commits (#11250).
// A waiter that parked between the in-tx wake and Commit had a re-check that
// missed the uncommitted watermark and a wait row the in-tx wake could not see;
// this detached, bounded, best-effort re-wake reopens it immediately. A failure
// is logged at WARN and metered (outcome=error), never failing the already
// committed resweep.
func (s SupplyChainImpactWinnersStore) wakeWinnersWaitsAfterCommit(ctx context.Context, watermark time.Time) {
	if s.skipWinnersPostCommitWake || watermark.IsZero() {
		return
	}
	s.wakeWinnersWaitsAfterCommitWithin(ctx, watermark, WinnersPostCommitWakeTimeout)
}

// wakeWinnersWaitsAfterCommitWithin is wakeWinnersWaitsAfterCommit with an
// explicit timeout bound for unit tests.
func (s SupplyChainImpactWinnersStore) wakeWinnersWaitsAfterCommitWithin(
	ctx context.Context,
	watermark time.Time,
	timeout time.Duration,
) {
	execDB, ok := s.DB.(db.ExecQueryer)
	if !ok {
		return
	}
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if _, err := wakeWinnersWatermark(wakeCtx, execDB, s.Instruments, telemetry.WaitingWakeSiteWinnersPostCommit,
		watermark.UTC(), time.Now().UTC()); err != nil {
		slog.WarnContext(context.WithoutCancel(ctx),
			"winners post-commit waiting wake failed; the audit and backstop still bound the miss",
			slog.String("queue", "reducer"),
			slog.String("op", "winners_post_commit_wake"),
			slog.String("error", err.Error()),
			slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError),
		)
	}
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

// The waiting-wake requeue counter (#11615, #11624) counts rows that left the
// waiting set-aside, and its contract says a rolled-back transaction must not
// count. A wake runs inside several caller-owned transactions (the projector
// Ack, the relationship activation, the winners watermark tick, the backfill
// readiness publish), so the wake itself cannot know when its transaction
// commits. The transaction owner opens a deferral with deferWakeRequeues,
// runs its wakes on the returned context, and calls flush only after Commit
// succeeds; a rollback drops the deferral and the counter never moves.
//
// A wake on a context with no deferral is an autocommit statement and emits
// at once. The sibling outcome counter (eshu_dp_reducer_waiting_wake_total)
// is deliberately not deferred: it counts statements, so it still records a
// wake whose transaction later rolled back, and the two counters diverge by
// exactly the rolled-back wakes.

// deferredWakeRequeuesKey is the context key of one transaction's deferral.
type deferredWakeRequeuesKey struct{}

// deferredWakeRequeues accumulates the reopened-row count of one transaction's
// wakes until its owner reports the commit. It is safe for concurrent use.
type deferredWakeRequeues struct {
	pending atomic.Int64
}

// deferWakeRequeues opens a deferral for one transaction and returns the
// context its wakes must run on.
func deferWakeRequeues(ctx context.Context) (context.Context, *deferredWakeRequeues) {
	deferred := &deferredWakeRequeues{}
	return withDeferredWakeRequeues(ctx, deferred), deferred
}

// withDeferredWakeRequeues attaches an existing deferral to ctx.
func withDeferredWakeRequeues(ctx context.Context, deferred *deferredWakeRequeues) context.Context {
	return context.WithValue(ctx, deferredWakeRequeuesKey{}, deferred)
}

// flush emits the accumulated count and resets it, so a second flush is a
// no-op. Call it only after the owning transaction committed.
func (d *deferredWakeRequeues) flush(ctx context.Context, instruments *telemetry.Instruments) {
	if d == nil {
		return
	}
	emitWaitingWakeRequeue(ctx, instruments, d.pending.Swap(0))
}

// recordWaitingWakeRequeue counts the rows one wake statement reopened: it
// joins the transaction's deferral when ctx carries one and emits at once
// otherwise (the statement was its own commit).
func recordWaitingWakeRequeue(ctx context.Context, instruments *telemetry.Instruments, reopened int64) {
	if reopened <= 0 {
		return
	}
	if deferred, ok := ctx.Value(deferredWakeRequeuesKey{}).(*deferredWakeRequeues); ok && deferred != nil {
		deferred.pending.Add(reopened)
		return
	}
	emitWaitingWakeRequeue(ctx, instruments, reopened)
}
