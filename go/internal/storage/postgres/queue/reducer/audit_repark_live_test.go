// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12621 waiting-audit reconcile versus re-park proofs: with the audit held between its queue status read and its wait-row DELETE, a concurrent re-park Fail keeps its wait row whether it commits before the reconcile lock, holds the wait row uncommitted (the audit skips without waiting), or arrives while the audit already holds the wait row; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	reparkScopeID = "waiting-scope-audit-repark"
	reparkItemID  = "wi-audit-repark"
)

// reparkFixture is one parked item that a second worker has re-claimed while
// its wait row survives: the state in which the audit decides to reconcile.
type reparkFixture struct {
	base, failConn, auditConn *sql.DB
	failQ                     ReducerQueue
	intent                    reducercontract.Intent
	clock                     time.Time
}

func newReparkFixture(t *testing.T, ctx context.Context) reparkFixture {
	t.Helper()
	base, targetDSN := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	seedWaitingScope(t, ctx, base, reparkScopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, reparkItemID, reparkScopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)
	seedQ := newFailParkQueue(pgshared.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	intent, ok, err := seedQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("seed Claim() = (%v, %v), want claimed row", ok, err)
	}
	if err := seedQ.Fail(ctx, intent, notYetActive(reparkScopeID, "g1")); err != nil {
		t.Fatalf("seed Fail() = %v", err)
	}
	f := reparkFixture{
		base:      base,
		failConn:  openReducerFairnessClaimerDB(t, ctx, targetDSN),
		auditConn: openReducerFairnessClaimerDB(t, ctx, targetDSN),
		clock:     clock.Add(WaitingBackstopDelay + time.Minute),
	}
	f.failQ = newFailParkQueue(pgshared.SQLDB{DB: f.failConn}, "repark-worker", &f.clock, reducer.DomainSQLRelationshipMaterialization)
	f.intent, ok, err = f.failQ.Claim(ctx)
	if err != nil || !ok || f.intent.IntentID != reparkItemID {
		t.Fatalf("re-Claim() = (%q, %v, %v), want %s", f.intent.IntentID, ok, err, reparkItemID)
	}
	if got := readWaitingRow(t, ctx, base, reparkItemID); got.status != "claimed" || got.waitRows != 1 {
		t.Fatalf("before audit: status=%q waitRows=%d, want claimed/1", got.status, got.waitRows)
	}
	return f
}

func (f reparkFixture) repark(ctx context.Context, queue ReducerQueue) <-chan error {
	done := make(chan error, 1)
	go func() { done <- queue.Fail(ctx, f.intent, notYetActive(reparkScopeID, "g1")) }()
	return done
}

type reparkAuditResult struct {
	reconciled int64
	err        error
}

// audit runs one production audit pass in the background. returned mirrors
// the pass error for statementPause.await.
func (f reparkFixture) audit(t *testing.T, ctx context.Context, database db.ExecQueryer) (<-chan reparkAuditResult, <-chan error, sdkmetric.Reader) {
	t.Helper()
	instruments, reader := newEnqueueInstruments(t)
	done := make(chan reparkAuditResult, 1)
	returned := make(chan error, 1)
	go func() {
		_, reconciled, _, err := AuditWaitingItems(ctx, database, instruments, f.clock, DefaultWaitingAuditInterval, 100)
		done <- reparkAuditResult{reconciled: reconciled, err: err}
		returned <- err
	}()
	return done, returned, reader
}

func requireReparked(t *testing.T, ctx context.Context, base *sql.DB) {
	t.Helper()
	got := readWaitingRow(t, ctx, base, reparkItemID)
	if got.status != "retrying" || got.waitRows != 1 {
		t.Fatalf("after re-park and audit: status=%q waitRows=%d, want retrying/1 (the audit deleted the re-parked wait row)",
			got.status, got.waitRows)
	}
}

func requireSkipped(t *testing.T, reader sdkmetric.Reader, reason string, want int64) {
	t.Helper()
	got := counterWithLabels(collectAckParkMetrics(t, reader), "eshu_dp_reducer_waiting_reconcile_skipped_total",
		map[string]string{
			"reason":        reason,
			"failure_class": reducercontract.GenerationActivationNotReadyFailureClass,
		})
	if got != want {
		t.Fatalf("reconcile_skipped{reason=%s} = %d, want %d", reason, got, want)
	}
}

// auditStatusPauseDB pauses the audit after its unlocked queue status read,
// before whatever it does next (a DELETE, or BEGIN of the reconcile).
type auditStatusPauseDB struct {
	pgshared.SQLDB
	pause *statementPause
	armed *bool
}

func (d auditStatusPauseDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := d.SQLDB.QueryContext(ctx, query, args...)
	if query == waitingQueueStateQuery {
		*d.armed = true
	}
	return rows, err
}

func (d auditStatusPauseDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	d.hold(ctx)
	return d.SQLDB.ExecContext(ctx, query, args...)
}

func (d auditStatusPauseDB) Begin(ctx context.Context) (db.Transaction, error) {
	d.hold(ctx)
	return d.SQLDB.Begin(ctx)
}

func (d auditStatusPauseDB) hold(ctx context.Context) {
	if !*d.armed {
		return
	}
	*d.armed = false
	close(d.pause.reached)
	select {
	case <-d.pause.release:
	case <-ctx.Done():
	}
}

func newAuditStatusPauseDB(conn *sql.DB) auditStatusPauseDB {
	return auditStatusPauseDB{SQLDB: pgshared.SQLDB{DB: conn}, pause: newStatementPause(), armed: new(bool)}
}

// auditDeletePauseDB pauses the audit immediately before its wait-row DELETE,
// whether the DELETE runs on the pool or inside a transaction.
type auditDeletePauseDB struct {
	pausingActivationDB
}

func (d auditDeletePauseDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	pausingActivationTx{pauses: d.pauses}.pause(ctx, query)
	return d.SQLDB.ExecContext(ctx, query, args...)
}

// TestWaitingAuditReparkCommitsBeforeReconcileLive is the #12621 regression:
// the audit reads 'claimed', the handler's Fail re-parks and commits, and the
// audit's reconcile must leave the adopted wait row in place.
func TestWaitingAuditReparkCommitsBeforeReconcileLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f := newReparkFixture(t, ctx)
	auditDB := newAuditStatusPauseDB(f.auditConn)
	audited, returned, reader := f.audit(t, ctx, auditDB)
	auditDB.pause.await(t, returned)

	requireReturnsNil(t, "re-park Fail()", f.repark(ctx, f.failQ))
	close(auditDB.pause.release)

	got := <-audited
	if got.err != nil {
		t.Fatalf("AuditWaitingItems() error = %v", got.err)
	}
	requireReparked(t, ctx, f.base)
	if got.reconciled != 0 {
		t.Fatalf("reconciled = %d, want 0", got.reconciled)
	}
	requireSkipped(t, reader, "queue_row_parked", 1)
}

// parkCommitPauseDB pauses the re-park after its writes and before COMMIT, so
// it holds the queue row and the wait row uncommitted.
type parkCommitPauseDB struct {
	pgshared.SQLDB
	pause *statementPause
}

func (d parkCommitPauseDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return parkCommitPauseTx{Transaction: tx, ctx: ctx, pause: d.pause}, nil
}

type parkCommitPauseTx struct {
	db.Transaction
	ctx   context.Context
	pause *statementPause
}

func (tx parkCommitPauseTx) Commit() error {
	close(tx.pause.reached)
	select {
	case <-tx.pause.release:
	case <-tx.ctx.Done():
	}
	return tx.Transaction.Commit()
}

// TestWaitingAuditReconcileSkipsUncommittedReparkLive holds the re-park open
// with the wait row locked. The audit still reads 'claimed'; it must finish
// without waiting for the park and keep the row.
func TestWaitingAuditReconcileSkipsUncommittedReparkLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f := newReparkFixture(t, ctx)
	auditDB := newAuditStatusPauseDB(f.auditConn)
	audited, returned, reader := f.audit(t, ctx, auditDB)
	auditDB.pause.await(t, returned)

	commit := newStatementPause()
	parkQ := f.failQ
	parkQ.database = parkCommitPauseDB{SQLDB: pgshared.SQLDB{DB: f.failConn}, pause: commit}
	failed := f.repark(ctx, parkQ)
	commit.await(t, failed)
	close(auditDB.pause.release)

	var got reparkAuditResult
	select {
	case got = <-audited:
	case <-time.After(15 * time.Second):
		close(commit.release)
		t.Fatal("audit waited on the uncommitted re-park; the reconcile must not wait for a row lock")
	}
	close(commit.release)
	requireReturnsNil(t, "re-park Fail()", failed)
	if got.err != nil {
		t.Fatalf("AuditWaitingItems() error = %v", got.err)
	}
	requireReparked(t, ctx, f.base)
	if got.reconciled != 0 {
		t.Fatalf("reconciled = %d, want 0", got.reconciled)
	}
	requireSkipped(t, reader, "wait_row_unavailable", 1)
}

// TestWaitingAuditReparkDuringReconcileDeleteLive holds the audit at its
// DELETE and starts the re-park there. The re-park either finishes (nothing
// stops it) or queues behind the audit's wait-row lock; either way its wait
// row must exist afterwards. When the audit commits its delete before the
// re-park inserts, the re-park writes a fresh row (restarting first_deferred_at
// as documented on InsertWaitingItemQuery).
func TestWaitingAuditReparkDuringReconcileDeleteLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f := newReparkFixture(t, ctx)
	remove := newStatementPause()
	auditDB := auditDeletePauseDB{pausingActivationDB{
		SQLDB:  pgshared.SQLDB{DB: f.auditConn},
		pauses: map[string]*statementPause{deleteWaitingRowQuery: remove},
	}}
	auditPID, failPID := backendPID(t, ctx, f.auditConn), backendPID(t, ctx, f.failConn)
	audited, returned, reader := f.audit(t, ctx, auditDB)
	remove.await(t, returned)

	failed := f.repark(ctx, f.failQ)
	waitForReturnOrBlock(t, ctx, f.base, failed, failPID, auditPID)
	close(remove.release)

	got := <-audited
	if got.err != nil {
		t.Fatalf("AuditWaitingItems() error = %v", got.err)
	}
	requireReturnsNil(t, "re-park Fail()", failed)
	requireReparked(t, ctx, f.base)
	requireSkipped(t, reader, "queue_row_parked", 0)
}

// waitForReturnOrBlock returns once the re-park has finished or is queued
// behind the audit backend. A finished result is put back for the caller.
func waitForReturnOrBlock(t *testing.T, ctx context.Context, base *sql.DB, done <-chan error, pid, blockerPID int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(done) > 0 {
			return
		}
		var blocked bool
		if err := base.QueryRowContext(ctx, `SELECT $2::int = ANY(pg_blocking_pids($1))`, pid, blockerPID).Scan(&blocked); err != nil {
			t.Fatalf("read blockers: %v", err)
		}
		if blocked {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("re-park neither returned nor queued behind the audit")
}
