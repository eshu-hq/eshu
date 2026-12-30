// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12617 atomic failIntent park proofs: a crash between the wait-row write and retry write cannot strand a retrying item without a wait row, claim-lost returns before any wait-row write, SQLSTATE 54000 commits the retry without a wait row, and concurrent failers plus a projector Ack waker on one key converge without deadlocks; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var errSimulatedFailParkCrash = errors.New("simulated worker crash mid-failIntent")

// crashInjectingFailDB wraps a real postgres.SQLDB (implementing both db.ExecQueryer
// and db.Beginner) so a live Postgres test can simulate a process crash on the
// Nth SQL operation of Fail, at Commit, or on a real Postgres SQLSTATE 54000
// rejection of the wait-row INSERT, without any production test hook.
type crashInjectingFailDB struct {
	inner              postgres.SQLDB
	failAtOp           int64 // 1-based SQL statement number to abort before executing
	terminateAtOp      int64 // 1-based in-transaction statement at which to kill the backend
	killer             *sql.DB
	failOnCommit       bool
	raise54000OnInsert bool

	opCount    atomic.Int64
	beginCalls atomic.Int64
}

// terminateOwnBackend kills the transaction's own Postgres backend from a
// second connection (pg_terminate_backend), simulating a worker whose
// connection dies mid-transaction: the server aborts the open transaction,
// so neither write survives, and the next statement on the dead connection
// returns the driver error. Best effort: the caller's statement then
// observes the terminated connection either way.
func (c *crashInjectingFailDB) terminateOwnBackend(ctx context.Context, tx db.Transaction) {
	rows, err := tx.QueryContext(ctx, `SELECT pg_backend_pid()`)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return
	}
	var pid int
	if err := rows.Scan(&pid); err != nil {
		return
	}
	_ = rows.Close()
	_, _ = c.killer.ExecContext(ctx, `SELECT pg_terminate_backend($1)`, pid)
}

func (c *crashInjectingFailDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if c.raise54000OnInsert && strings.Contains(query, "INSERT INTO reducer_waiting_items") {
		return c.inner.ExecContext(ctx, `DO $$ BEGIN RAISE EXCEPTION 'index row size 2800 exceeds btree version 4 maximum 2704' USING ERRCODE = '54000'; END $$;`)
	}
	if c.shouldCrash() {
		return nil, errSimulatedFailParkCrash
	}
	return c.inner.ExecContext(ctx, query, args...)
}

func (c *crashInjectingFailDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if c.shouldCrash() {
		return nil, errSimulatedFailParkCrash
	}
	return c.inner.QueryContext(ctx, query, args...)
}

func (c *crashInjectingFailDB) Begin(ctx context.Context) (db.Transaction, error) {
	c.beginCalls.Add(1)
	tx, err := c.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &crashInjectingFailTx{owner: c, tx: tx}, nil
}

func (c *crashInjectingFailDB) shouldCrash() bool {
	n := c.opCount.Add(1)
	return c.failAtOp > 0 && n == c.failAtOp
}

type crashInjectingFailTx struct {
	owner *crashInjectingFailDB
	tx    db.Transaction
}

func (t *crashInjectingFailTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if t.owner.raise54000OnInsert && strings.Contains(query, "INSERT INTO reducer_waiting_items") {
		// Execute a real SQLSTATE 54000 inside the Postgres transaction so the
		// server transitions the transaction to aborted (25P02), proving the
		// handler rolls back before retrying outside the aborted transaction.
		return t.tx.ExecContext(ctx, `DO $$ BEGIN RAISE EXCEPTION 'index row size 2800 exceeds btree version 4 maximum 2704' USING ERRCODE = '54000'; END $$;`)
	}
	if t.beforeStatement(ctx) {
		return nil, errSimulatedFailParkCrash
	}
	return t.tx.ExecContext(ctx, query, args...)
}

func (t *crashInjectingFailTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if t.beforeStatement(ctx) {
		return nil, errSimulatedFailParkCrash
	}
	return t.tx.QueryContext(ctx, query, args...)
}

// beforeStatement counts one in-transaction statement and reports whether
// to abort it with the simulated crash error. At terminateAtOp it instead
// kills the backend and lets the statement run onto the dead connection,
// so the failure is the server's, not an injected Go error.
func (t *crashInjectingFailTx) beforeStatement(ctx context.Context) bool {
	n := t.owner.opCount.Add(1)
	if t.owner.terminateAtOp > 0 && n == t.owner.terminateAtOp {
		t.owner.terminateOwnBackend(ctx, t.tx)
		return false
	}
	return t.owner.failAtOp > 0 && n == t.owner.failAtOp
}

func (t *crashInjectingFailTx) Commit() error {
	if t.owner.failOnCommit {
		// Simulate connection drop / process kill before commit reaches disk.
		_ = t.tx.Rollback()
		return errSimulatedFailParkCrash
	}
	return t.tx.Commit()
}

func (t *crashInjectingFailTx) Rollback() error {
	return t.tx.Rollback()
}

func newFailParkQueue(database db.ExecQueryer, owner string, clock *time.Time, domain reducercontract.Domain) reducerqueue.ReducerQueue {
	q := reducerqueue.NewReducerQueue(database, owner, time.Minute)
	q.ClaimDomain = domain
	q.RetryDelay = 30 * time.Second
	q.MaxAttempts = 3
	q.Now = func() time.Time { return *clock }
	return q
}

// TestReducerQueueFailParkIsAtomicAgainstPostgres is the #12617 live Postgres
// regression proof. On current main failIntent issues the retry UPDATE and the
// reducer_waiting_items INSERT as separate autocommits, so a crash between them
// leaves a retrying row with visible_at = now+10m and zero wait rows; the
// projector Ack wake never finds it and the item is stranded. With the fix both
// writes commit in one transaction (retry UPDATE first, then wait INSERT), so a
// crash leaves either the claimed row intact (recoverable by lease expiry) or
// both rows committed (reopened immediately by projector Ack).
func TestReducerQueueFailParkIsAtomicAgainstPostgres(t *testing.T) {
	t.Run("crash_between_retry_and_wait_writes_does_not_strand", func(t *testing.T) {
		ctx := context.Background()
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-crash"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
		addOwnGateItem(t, ctx, base, "wi-atomic-crash", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

		claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		intent, ok, err := claimQ.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
		}

		// Simulate a kill after the first SQL statement in Fail and before the
		// second statement executes.
		crashDB := &crashInjectingFailDB{inner: postgres.SQLDB{DB: base}, failAtOp: 2}
		failQ := newFailParkQueue(crashDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		err = failQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
		if !errors.Is(err, errSimulatedFailParkCrash) {
			t.Fatalf("Fail() error = %v, want %v", err, errSimulatedFailParkCrash)
		}

		// Run the real projector Ack for g1.
		activatePendingGen(t, ctx, base, scopeID, "g1", &clock)

		state := readWaitingRow(t, ctx, base, "wi-atomic-crash")
		if state.status == "claimed" {
			// Atomic rollback path: the item stayed claimed with no orphan wait
			// row, so lease expiry recovers it cleanly.
			if state.waitRows != 0 {
				t.Fatalf("after rolled-back crash: waitRows = %d, want 0", state.waitRows)
			}
			// Advance past the 1-minute lease (still well below the 10m backstop)
			// and verify a fresh worker reclaims and finishes the item.
			reclaimClock := clock.Add(2 * time.Minute)
			reclaimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-2", &reclaimClock, reducer.DomainSQLRelationshipMaterialization)
			reclaimed, ok, err := reclaimQ.Claim(ctx)
			if err != nil || !ok || reclaimed.IntentID != "wi-atomic-crash" {
				t.Fatalf("lease-expiry reclaim after rolled-back crash = (%q, %v, %v), want wi-atomic-crash", reclaimed.IntentID, ok, err)
			}
			if err := reclaimQ.Ack(ctx, reclaimed, reducercontract.Result{}); err != nil {
				t.Fatalf("Ack after reclaim: %v", err)
			}
			return
		}

		// If Fail committed status='retrying', its wait row must have committed
		// with it so activatePendingGen reopened visible_at and the item is
		// claimable immediately at clock (not stranded until clock+10m).
		nextQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-2", &clock, reducer.DomainSQLRelationshipMaterialization)
		claimed, ok, err := nextQ.Claim(ctx)
		if err != nil {
			t.Fatalf("post-Ack Claim() error = %v", err)
		}
		if !ok {
			t.Fatalf("stranded work item after mid-Fail crash and projector Ack: status=%q waitRows=%d visible_at=%v (clock=%v)",
				state.status, state.waitRows, state.visibleAt, clock)
		}
		if claimed.IntentID != "wi-atomic-crash" {
			t.Fatalf("post-Ack Claim() got %q, want wi-atomic-crash", claimed.IntentID)
		}
	})

	t.Run("crash_at_commit_rolls_back_both_writes", func(t *testing.T) {
		ctx := context.Background()
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-commit-crash"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
		addOwnGateItem(t, ctx, base, "wi-atomic-commit", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

		claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		intent, ok, err := claimQ.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
		}

		crashDB := &crashInjectingFailDB{inner: postgres.SQLDB{DB: base}, failOnCommit: true}
		failQ := newFailParkQueue(crashDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		err = failQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
		if !errors.Is(err, errSimulatedFailParkCrash) {
			t.Fatalf("Fail() error = %v, want %v (Begin calls=%d)", err, errSimulatedFailParkCrash, crashDB.beginCalls.Load())
		}

		state := readWaitingRow(t, ctx, base, "wi-atomic-commit")
		if state.status != "claimed" || state.waitRows != 0 {
			t.Fatalf("after commit crash: status=%q waitRows=%d, want claimed/0", state.status, state.waitRows)
		}
	})

	t.Run("crash_before_post_commit_recheck_still_wakes_on_ack", func(t *testing.T) {
		ctx := context.Background()
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-recheck-crash"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
		addOwnGateItem(t, ctx, base, "wi-atomic-recheck", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

		claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		intent, ok, err := claimQ.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
		}

		// Op 1 = retry UPDATE, Op 2 = wait INSERT (both inside committed tx),
		// Op 3 = post-commit satisfaction re-check on the pool.
		crashDB := &crashInjectingFailDB{inner: postgres.SQLDB{DB: base}, failAtOp: 3}
		failQ := newFailParkQueue(crashDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		err = failQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
		if !errors.Is(err, errSimulatedFailParkCrash) {
			t.Fatalf("Fail() error = %v, want %v", err, errSimulatedFailParkCrash)
		}

		state := readWaitingRow(t, ctx, base, "wi-atomic-recheck")
		if state.status != "retrying" || state.waitRows != 1 {
			t.Fatalf("after post-commit recheck crash: status=%q waitRows=%d, want retrying/1", state.status, state.waitRows)
		}

		activatePendingGen(t, ctx, base, scopeID, "g1", &clock)
		nextQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-2", &clock, reducer.DomainSQLRelationshipMaterialization)
		claimed, ok, err := nextQ.Claim(ctx)
		if err != nil || !ok || claimed.IntentID != "wi-atomic-recheck" {
			t.Fatalf("post-Ack Claim() = (%q, %v, %v), want immediate claim of wi-atomic-recheck", claimed.IntentID, ok, err)
		}
	})

	t.Run("claim_lost_writes_no_wait_row", func(t *testing.T) {
		ctx := context.Background()
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-claim-lost"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
		addOwnGateItem(t, ctx, base, "wi-atomic-lost", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

		claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		intent, ok, err := claimQ.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
		}

		// Simulate lease takeover by another worker before stale worker Fails.
		if _, err := base.ExecContext(ctx,
			`UPDATE fact_work_items SET lease_owner = 'worker-2' WHERE work_item_id = $1`, intent.IntentID); err != nil {
			t.Fatalf("reassign lease owner: %v", err)
		}

		err = claimQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
		if !errors.Is(err, reducerqueue.ErrReducerClaimRejected) {
			t.Fatalf("stale Fail() error = %v, want %v", err, reducerqueue.ErrReducerClaimRejected)
		}
		state := readWaitingRow(t, ctx, base, "wi-atomic-lost")
		if state.status != "claimed" || state.waitRows != 0 {
			t.Fatalf("after claim-lost Fail: status=%q waitRows=%d, want claimed/0 (claim-lost must write no wait row)", state.status, state.waitRows)
		}
	})

	t.Run("index_row_rejected_54000_commits_retry_without_wait_row", func(t *testing.T) {
		ctx := context.Background()
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-54000"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
		addOwnGateItem(t, ctx, base, "wi-atomic-54000", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

		claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		intent, ok, err := claimQ.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
		}

		rejectDB := &crashInjectingFailDB{inner: postgres.SQLDB{DB: base}, raise54000OnInsert: true}
		failQ := newFailParkQueue(rejectDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
		if err := failQ.Fail(ctx, intent, notYetActive(scopeID, "g1")); err != nil {
			t.Fatalf("Fail() on SQLSTATE 54000 error = %v, want nil (retry must commit without wait row)", err)
		}
		state := readWaitingRow(t, ctx, base, "wi-atomic-54000")
		if state.status != "retrying" || state.waitRows != 0 {
			t.Fatalf("after 54000 Fail: status=%q waitRows=%d, want retrying/0", state.status, state.waitRows)
		}
		if !state.visibleAt.Valid || state.visibleAt.Time.Sub(clock) < 9*time.Minute {
			t.Fatalf("after 54000 Fail: visible_at=%v, want ~10m backstop from %v", state.visibleAt, clock)
		}
	})

	t.Run("concurrent_repark_failers_and_ack_waker_do_not_deadlock", func(t *testing.T) {
		ctx := context.Background()
		base, targetDSN := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID := "fail-park-atomic-lockorder"
		seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)

		const items = 8
		ids := make([]string, items)
		for i := range items {
			id := "wi-lockorder-" + string(rune('a'+i))
			ids[i] = id
			addOwnGateItem(t, ctx, base, id, scopeID, "g1", reducer.DomainDeployableUnitCorrelation, clock)
		}

		// Park every row once so each already has a reducer_waiting_items row,
		// then advance past the backstop and re-claim all rows so concurrent
		// Failers hit the ON CONFLICT DO UPDATE path while Ack wakes the key.
		seedQ := newFailParkQueue(postgres.SQLDB{DB: base}, "seed-worker", &clock, reducer.DomainDeployableUnitCorrelation)
		for range items {
			intent, ok, err := seedQ.Claim(ctx)
			if err != nil || !ok {
				t.Fatalf("seed Claim: ok=%v err=%v", ok, err)
			}
			if err := seedQ.Fail(ctx, intent, notYetActive(scopeID, "g1")); err != nil {
				t.Fatalf("seed Fail %s: %v", intent.IntentID, err)
			}
		}

		reparkClock := clock.Add(reducerqueue.WaitingBackstopDelay + time.Minute)
		claimed := make([]reducercontract.Intent, 0, items)
		for i := range items {
			conn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			q := newFailParkQueue(postgres.SQLDB{DB: conn}, "repark-worker-"+string(rune('a'+i)), &reparkClock, reducer.DomainDeployableUnitCorrelation)
			intent, ok, err := q.Claim(ctx)
			if err != nil || !ok {
				t.Fatalf("re-claim %d: ok=%v err=%v", i, ok, err)
			}
			claimed = append(claimed, intent)
		}

		start := make(chan struct{})
		errCh := make(chan error, items+1)
		var wg sync.WaitGroup
		for i, intent := range claimed {
			wg.Add(1)
			go func(idx int, item reducercontract.Intent) {
				defer wg.Done()
				conn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
				q := newFailParkQueue(postgres.SQLDB{DB: conn}, "repark-worker-"+string(rune('a'+idx)), &reparkClock, reducer.DomainDeployableUnitCorrelation)
				<-start
				if err := q.Fail(ctx, item, notYetActive(scopeID, "g1")); err != nil {
					errCh <- err
				}
			}(i, intent)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
			<-start
			if err := activatePendingGenErr(ctx, conn, scopeID, "g1", &reparkClock); err != nil {
				errCh <- err
			}
		}()

		close(start)
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent failer vs Ack waker error (must not deadlock): %v", err)
		}

		// Every item must be immediately claimable at reparkClock with zero
		// lingering wait rows (woken by either Ack or the post-commit recheck).
		drainQ := newFailParkQueue(postgres.SQLDB{DB: base}, "drain-worker", &reparkClock, reducer.DomainDeployableUnitCorrelation)
		for range items {
			intent, ok, err := drainQ.Claim(ctx)
			if err != nil || !ok {
				t.Fatalf("post-race Claim: ok=%v err=%v (stranded wait?)", ok, err)
			}
			if err := drainQ.Ack(ctx, intent, reducercontract.Result{}); err != nil {
				t.Fatalf("post-race Ack %s: %v", intent.IntentID, err)
			}
		}
		for _, id := range ids {
			state := readWaitingRow(t, ctx, base, id)
			if state.status != "succeeded" || state.waitRows != 0 {
				t.Fatalf("%s final state = %s / %d wait rows, want succeeded / 0", id, state.status, state.waitRows)
			}
		}
	})
}
