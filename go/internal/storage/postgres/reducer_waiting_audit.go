// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

// ReducerWaitingAuditor runs AuditWaitingItems on an interval (#10876
// decision 4). The audit is idempotent, so every reducer replica may run
// one without a lease. The batch SELECT runs outside an explicit
// transaction (autocommit), so its FOR UPDATE SKIP LOCKED row locks release
// when the SELECT finishes and concurrent auditors can evaluate overlapping
// batches; the overlap stays benign because the wake is idempotent and each
// reconcile locks its wait row without waiting (reconcileWaitingRow). Claims
// never wait for the audit — parked rows stay claimable through their
// backstop — and a missed wake is bounded by two audit cycles plus one claim
// latency.
type ReducerWaitingAuditor struct {
	// Queue supplies the database, clock, and instruments.
	Queue ReducerQueue
	// Interval is the delay between cycles; zero means
	// DefaultWaitingAuditInterval (5 minutes).
	Interval time.Duration
	// BatchSize bounds one audit pass; zero means
	// DefaultWaitingAuditBatchSize.
	BatchSize int
	// Logger receives one line per cycle that reopened or reconciled rows,
	// plus failures. Nil disables logging.
	Logger *slog.Logger
	// Now and Wait are test seams; nil means time.Now and a timer.
	Now  func() time.Time
	Wait func(context.Context, time.Duration) error
}

// Run audits once at startup, then once per interval until ctx ends.
func (s ReducerWaitingAuditor) Run(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.AuditOnce(ctx)
		if err := s.wait(ctx, s.interval()); err != nil {
			return err
		}
	}
}

// AuditOnce runs one bounded audit pass and records the per-reason gauges. A
// failed pass is logged, never returned: the next cycle retries, and parked
// rows stay correct through the backstop meanwhile.
func (s ReducerWaitingAuditor) AuditOnce(ctx context.Context) {
	now := s.clock()
	reopened, reconciled, missed, err := AuditWaitingItems(
		ctx, s.Queue.database, s.Queue.Instruments, now, s.interval(), s.batchSize())
	if err != nil {
		s.log(ctx, "reducer waiting audit failed", slog.String("error", err.Error()))
		return
	}
	if reopened > 0 || reconciled > 0 || missed > 0 {
		s.log(ctx, "reducer waiting audit pass",
			slog.Int64("reopened", reopened),
			slog.Int64("reconciled", reconciled),
			slog.Int64("missed_wake", missed))
	}
	s.recordGauges(ctx)
}

// recordGauges publishes the per-reason waiting count and oldest-age gauges
// (acceptance criterion 7): the number of parked waits and the oldest age,
// by failure class.
func (s ReducerWaitingAuditor) recordGauges(ctx context.Context) {
	inst := s.Queue.Instruments
	if inst == nil || inst.ReducerWaitingCount == nil || inst.ReducerWaitingOldestAge == nil {
		return
	}
	counts, err := WaitingCounts(ctx, s.Queue.database)
	if err != nil {
		s.log(ctx, "reducer waiting counts failed", slog.String("error", err.Error()))
		return
	}
	for _, row := range counts {
		attrs := metric.WithAttributes(telemetry.AttrFailureClass(row.FailureClass))
		inst.ReducerWaitingCount.Record(ctx, row.Count, attrs)
		inst.ReducerWaitingOldestAge.Record(ctx, row.OldestAge.Milliseconds()/1000, attrs)
	}
}

func (s ReducerWaitingAuditor) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s ReducerWaitingAuditor) interval() time.Duration {
	if s.Interval > 0 {
		return s.Interval
	}
	return DefaultWaitingAuditInterval
}

func (s ReducerWaitingAuditor) batchSize() int {
	if s.BatchSize > 0 {
		return s.BatchSize
	}
	return DefaultWaitingAuditBatchSize
}

func (s ReducerWaitingAuditor) wait(ctx context.Context, d time.Duration) error {
	if s.Wait != nil {
		return s.Wait(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s ReducerWaitingAuditor) log(ctx context.Context, msg string, attrs ...slog.Attr) {
	if s.Logger == nil {
		return
	}
	s.Logger.LogAttrs(ctx, slog.LevelInfo, msg, attrs...)
}

// waitingAuditRow is one parked wait the audit evaluates.
type waitingAuditRow struct {
	workItemID   string
	kind         WaitingWakeKind
	keyJSON      string
	key          waitingKey
	scopeID      string
	generationID string
	domain       string
	failureClass string
	firstSeen    time.Time
}

// selectWaitingAuditBatchQuery reads the oldest parked waits for one audit
// pass. FOR UPDATE SKIP LOCKED skips rows a concurrent writer holds at
// SELECT time instead of stacking behind them, but the SELECT runs outside
// an explicit transaction (autocommit), so the locks release when it
// finishes: concurrent auditors may evaluate overlapping batches, and the
// idempotent wake plus the locked reconcile keep the overlap benign.
const selectWaitingAuditBatchQuery = `
SELECT work_item_id, waits_for_kind, waits_for_key, scope_id, generation_id,
       domain, failure_class, first_deferred_at
FROM reducer_waiting_items
ORDER BY first_deferred_at
LIMIT $1
FOR UPDATE SKIP LOCKED
`

// AuditWaitingItems re-evaluates up to limit parked waits and reopens the
// satisfied ones. It returns reopened and reconciled (dangling wait rows
// dropped because their queue row already moved on) counts. Missed wakes —
// rows satisfied more than two audit intervals after they parked, meaning
// an earlier pass should have caught them — are counted separately so the
// seeded audit test can assert the audit finds a planted miss within its
// stated bound. database must also implement db.Beginner when a row needs
// reconciling.
func AuditWaitingItems(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	now time.Time,
	interval time.Duration,
	limit int,
) (reopened, reconciled, missed int64, err error) {
	if limit <= 0 {
		limit = DefaultWaitingAuditBatchSize
	}
	rows, err := database.QueryContext(ctx, selectWaitingAuditBatchQuery, limit)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("select waiting audit batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var batch []waitingAuditRow
	for rows.Next() {
		var row waitingAuditRow
		var kind, keyJSON string
		var firstSeen time.Time
		if err := rows.Scan(&row.workItemID, &kind, &keyJSON, &row.scopeID,
			&row.generationID, &row.domain, &row.failureClass, &firstSeen); err != nil {
			return 0, 0, 0, fmt.Errorf("scan waiting audit batch: %w", err)
		}
		row.kind = WaitingWakeKind(kind)
		row.keyJSON = keyJSON
		row.firstSeen = firstSeen.UTC()
		if err := json.Unmarshal([]byte(keyJSON), &row.key); err != nil {
			return 0, 0, 0, fmt.Errorf("decode waiting audit key: %w", err)
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("iterate waiting audit batch: %w", err)
	}

	// wokenKeys dedupes the pass: one wake statement per waits-for key. Rows
	// sharing a key are resolved by the same statement, so a sibling the
	// wake already consumed counts as reopened, never as reconciled.
	wokenKeys := map[string]bool{}
	for _, row := range batch {
		wakeKey := string(row.kind) + "\x00" + row.keyJSON
		if wokenKeys[wakeKey] {
			reopened++
			recordWaitingFallbackResolved(ctx, instruments, row.failureClass, telemetry.WaitingWakeOutcomeReopened)
			if interval > 0 && now.Sub(row.firstSeen) > 2*interval {
				missed++
				recordWaitingMissedWake(ctx, instruments)
			}
			continue
		}
		parked, err := waitingQueueRowParked(ctx, database, row.workItemID, row.failureClass)
		if err != nil {
			return reopened, reconciled, missed, err
		}
		if !parked {
			cleared, err := reconcileWaitingRow(ctx, database, instruments, row)
			if err != nil {
				return reopened, reconciled, missed, fmt.Errorf("reconcile moved waiting queue row: %w", err)
			}
			if cleared {
				reconciled++
				recordWaitingFallbackResolved(ctx, instruments, row.failureClass, telemetry.WaitingAuditOutcomeReconciled)
			}
			continue
		}
		scopeID, generationID, producerDomain := row.scopeID, row.generationID, producerDomainForClass(row.failureClass)
		if row.kind == WaitingKindProducerTerminal && row.key.ScopeID == "" && row.key.ProducerDomain != "" {
			// #11000: a domain-only wait names no scope or generation, so
			// the legacy scope-pinned branch can never match; the audit
			// evaluates the quiescence branch on the parked domain instead.
			scopeID, generationID, producerDomain = "", "", row.key.ProducerDomain
		}
		satisfied, err := waitingSatisfied(
			ctx, database, row.kind,
			scopeID, generationID, producerDomain,
			row.key.EnqueuedAt, row.workItemID, row.key.Domains, row.key.BlockingScopeIDs,
			waitingPhaseRequirement{Keyspace: row.key.Keyspace, Phase: row.key.Phase, AcceptanceUnitID: row.key.AcceptanceUnitID}, row.firstSeen,
		)
		if err != nil {
			return reopened, reconciled, missed, err
		}
		if !satisfied {
			continue
		}
		if _, _, err := wakeWaitingByKey(ctx, database, instruments, WaitingWakeSiteAudit,
			row.kind, row.keyJSON, now); err != nil {
			return reopened, reconciled, missed, err
		}
		wokenKeys[wakeKey] = true
		reopened++
		recordWaitingFallbackResolved(ctx, instruments, row.failureClass, telemetry.WaitingWakeOutcomeReopened)
		if interval > 0 && now.Sub(row.firstSeen) > 2*interval {
			missed++
			recordWaitingMissedWake(ctx, instruments)
		}
	}
	return reopened, reconciled, missed, nil
}

// lockWaitingRowQuery takes one wait row's lock without waiting. No returned
// row means another transaction holds it or it is already gone.
const lockWaitingRowQuery = `
SELECT 1 FROM reducer_waiting_items
WHERE work_item_id = $1 AND waits_for_kind = $2 AND waits_for_key = $3::jsonb
FOR UPDATE SKIP LOCKED
`

// deleteWaitingRowQuery drops one wait row without touching its queue row:
// the reconciliation path for waits whose queue row already left the parked
// state through another path (completion fanout, replay, supersede sweep).
const deleteWaitingRowQuery = `
DELETE FROM reducer_waiting_items
WHERE work_item_id = $1 AND waits_for_kind = $2 AND waits_for_key = $3::jsonb
`

// waitingQueueStateQuery reads the parked row's queue state so the audit
// never reopens work that already moved on. It takes no row lock.
const waitingQueueStateQuery = `
SELECT status, failure_class FROM fact_work_items WHERE work_item_id = $1
`

// waitingQueueRowParked reports whether the queue row is still parked under
// the wait's failure class. A missing row is not parked.
func waitingQueueRowParked(ctx context.Context, database db.ExecQueryer, workItemID, failureClass string) (bool, error) {
	var status string
	var class sql.NullString
	err := querySingleRow(ctx, database, waitingQueueStateQuery, []any{workItemID}, &status, &class)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read waiting queue state: %w", err)
	}
	return status == "retrying" && (!class.Valid || class.String == failureClass), nil
}

// reconcileWaitingRow drops one wait row whose queue row left the parked
// state, and reports whether it did. The caller's read of that state is only
// a hint: a concurrent Fail may re-park the item and adopt this same wait row
// before the delete runs (#12621). So one READ COMMITTED transaction
//
//  1. locks the wait row with SKIP LOCKED, skipping it when a re-park, a
//     wake, or another auditor holds it;
//  2. re-reads the queue row in a new statement, so a re-park committed
//     before the lock is visible and keeps its row;
//  3. deletes the row.
//
// A re-park that starts after step 1 blocks in its ON CONFLICT DO UPDATE
// until this transaction commits, then inserts the deleted row afresh. The
// transaction never waits for a row lock (step 2 is a plain read and step 3
// deletes the row step 1 holds), so it cannot be part of a lock cycle with
// the park transaction, the wake statements, or activation. A lock on the
// queue row instead would have to exclude the park's non-key UPDATE (FOR KEY
// SHARE does not), and would add an edge against the claim and ack paths.
//
// A skip counts eshu_dp_reducer_waiting_reconcile_skipped_total; the next
// pass re-evaluates the row.
func reconcileWaitingRow(
	ctx context.Context,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	row waitingAuditRow,
) (bool, error) {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return false, errors.New("waiting audit database must support Begin to reconcile a wait row")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin waiting reconcile: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	key := []any{row.workItemID, string(row.kind), row.keyJSON}
	var locked int64
	if err := querySingleRow(ctx, tx, lockWaitingRowQuery, key, &locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			recordWaitingReconcileSkipped(ctx, instruments, row.failureClass, telemetry.WaitingReconcileSkipRowUnavailable)
			return false, nil
		}
		return false, fmt.Errorf("lock waiting row: %w", err)
	}
	parked, err := waitingQueueRowParked(ctx, tx, row.workItemID, row.failureClass)
	if err != nil {
		return false, err
	}
	if parked {
		recordWaitingReconcileSkipped(ctx, instruments, row.failureClass, telemetry.WaitingReconcileSkipRowParked)
		return false, nil
	}
	res, err := tx.ExecContext(ctx, deleteWaitingRowQuery, key...)
	if err != nil {
		return false, fmt.Errorf("delete waiting row: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete waiting row rows affected: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit waiting reconcile: %w", err)
	}
	committed = true
	return affected > 0, nil
}

// recordWaitingReconcileSkipped counts one reconcile the audit left for a
// later pass, on eshu_dp_reducer_waiting_reconcile_skipped_total.
func recordWaitingReconcileSkipped(
	ctx context.Context,
	instruments *telemetry.Instruments,
	failureClass, reason string,
) {
	if instruments == nil || instruments.ReducerWaitingReconcileSkipped == nil {
		return
	}
	instruments.ReducerWaitingReconcileSkipped.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrFailureClass(failureClass),
		telemetry.AttrReason(reason),
	))
}

// producerDomainForClass returns the narrowed producer domain for a
// producer-terminal class, or "" when the class has no narrowing.
func producerDomainForClass(failureClass string) string {
	if entry, ok := WaitingDeferralByClass()[failureClass]; ok {
		return entry.ProducerDomain
	}
	return ""
}

// recordWaitingMissedWake counts one audit reopen that an earlier audit pass
// should have caught, on eshu_dp_reducer_waiting_missed_wake_total.
func recordWaitingMissedWake(ctx context.Context, instruments *telemetry.Instruments) {
	if instruments == nil || instruments.ReducerWaitingMissedWake == nil {
		return
	}
	instruments.ReducerWaitingMissedWake.Add(ctx, 1)
}

// WaitingCountsRow is one per-reason waiting aggregate for the operator
// gauges (acceptance criterion 7): the number of parked waits and the age of
// the oldest, by failure class.
type WaitingCountsRow struct {
	FailureClass string
	Count        int64
	OldestAge    time.Duration
}

// waitingCountsQuery aggregates the waiting table per reason. The oldest age
// derives from the minimum first_deferred_at, so one stuck wait stays
// visible no matter how many fresh waits arrive behind it.
const waitingCountsQuery = `
SELECT failure_class, count(*),
       EXTRACT(EPOCH FROM (now() - min(first_deferred_at)))::bigint
FROM reducer_waiting_items
GROUP BY failure_class
ORDER BY failure_class
`

// WaitingCounts returns the per-reason waiting aggregates.
func WaitingCounts(ctx context.Context, database db.ExecQueryer) ([]WaitingCountsRow, error) {
	rows, err := database.QueryContext(ctx, waitingCountsQuery)
	if err != nil {
		return nil, fmt.Errorf("count waiting items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WaitingCountsRow
	for rows.Next() {
		var row WaitingCountsRow
		var oldestSeconds int64
		if err := rows.Scan(&row.FailureClass, &row.Count, &oldestSeconds); err != nil {
			return nil, fmt.Errorf("scan waiting counts: %w", err)
		}
		row.OldestAge = time.Duration(oldestSeconds) * time.Second
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate waiting counts: %w", err)
	}
	return out, nil
}
