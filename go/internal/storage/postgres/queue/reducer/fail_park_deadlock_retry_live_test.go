// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12617 R1 park deadlock retry proof: session A holds FOR UPDATE on the committed wait row of a claimed item, the re-park Fail blocks on that wait row behind its own queue-row lock, and A then updates the queue row so Postgres aborts the park transaction with 40P01; Fail retries the whole transaction and parks (without the retry, Fail returns the 40P01); disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestReducerQueueFailParkDeadlockRetryLive drives the re-park deadlock the
// #12617 lock order cannot prevent and proves the bounded 40P01 retry (R1)
// converges. The interleaving is forced, not timed:
//
//  1. Session A takes FOR UPDATE on the committed wait row W of the claimed
//     item X. A's deadlock_timeout is raised to 30s and the Fail backend's
//     to 5s, so the Fail backend runs the deadlock detector first once the
//     cycle closes, and is therefore the victim (the same pin as
//     TestReducerContentionGateAckBatchDeadlockRetryLive).
//  2. Fail re-parks X: its retry UPDATE locks X, then its wait-row upsert
//     blocks on W behind A (proven by pg_blocking_pids polling, no sleeps).
//  3. A updates X's queue row. A waits on X while Fail waits on W, so the
//     detector aborts Fail's park transaction with 40P01 and A's UPDATE
//     proceeds.
//
// Without the retry, Fail returns that 40P01. With it the retry
// re-runs the whole park transaction once A commits: Fail returns nil, X is
// retrying with W present, and exactly one park_transaction deadlock retry
// is counted.
func TestReducerQueueFailParkDeadlockRetryLive(t *testing.T) {
	base, targetDSN := openWaitingDB(t, context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock := time.Now().UTC().Truncate(time.Second)
	const (
		scopeID = "fail-park-deadlock-retry"
		itemID  = "wi-park-deadlock"
	)
	seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, itemID, scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

	// First park: W now exists as a committed wait row.
	seedQ := newFailParkQueue(pgshared.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	intent, ok, err := seedQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("seed Claim() = (%v, %v), want claimed row", ok, err)
	}
	if err := seedQ.Fail(ctx, intent, notYetActive(scopeID, "g1")); err != nil {
		t.Fatalf("seed Fail() = %v", err)
	}
	if got := readWaitingRow(t, ctx, base, itemID); got.waitRows != 1 {
		t.Fatalf("first park: waitRows=%d, want 1", got.waitRows)
	}

	// Re-claim at the backstop: X is claimed again while W still exists.
	instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-live")
	reparkClock := clock.Add(WaitingBackstopDelay + time.Minute)
	failConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	failQ := newFailParkQueue(pgshared.SQLDB{DB: failConn}, "repark-worker", &reparkClock, reducer.DomainSQLRelationshipMaterialization)
	failQ.Instruments = instruments
	intent, ok, err = failQ.Claim(ctx)
	if err != nil || !ok || intent.IntentID != itemID {
		t.Fatalf("re-Claim() = (%q, %v, %v), want %s", intent.IntentID, ok, err, itemID)
	}

	// 1. Session A holds W with a raised deadlock_timeout, so the Fail
	// backend runs the detector first and is the deadlock victim.
	aConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	aTx, err := aConn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("session A begin: %v", err)
	}
	defer func() { _ = aTx.Rollback() }()
	if _, err := aTx.ExecContext(ctx, `SET LOCAL deadlock_timeout = '30s'`); err != nil {
		t.Fatalf("pin session A deadlock_timeout (needs superuser): %v", err)
	}
	var held int
	if err := aTx.QueryRowContext(ctx,
		`SELECT 1 FROM reducer_waiting_items WHERE work_item_id = $1 FOR UPDATE`, itemID).Scan(&held); err != nil {
		t.Fatalf("session A lock wait row: %v", err)
	}
	var aPID int
	if err := aTx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&aPID); err != nil {
		t.Fatalf("session A backend pid: %v", err)
	}
	failPID := backendPID(t, ctx, failConn)

	// Raise the Fail backend's deadlock_timeout to 5s (session-level, so it
	// covers the re-park below; failConn is a single-connection pool). Its
	// deadlock detector fires that long after its wait on W starts, so 5s
	// tolerates a stalled runner between the pg_blocking_pids poll and
	// session A's UPDATE, while staying below A's 30s so the Fail backend
	// still runs the detector first once the cycle closes and stays the
	// victim. At the 1s default, a stall over 1s before A's UPDATE could
	// let A become the victim instead and flake the test.
	if _, err := failConn.ExecContext(ctx, `SET deadlock_timeout = '5s'`); err != nil {
		t.Fatalf("pin Fail backend deadlock_timeout (needs superuser): %v", err)
	}

	// 2. The re-park blocks on W behind A while holding X.
	failed := make(chan error, 1)
	go func() { failed <- failQ.Fail(ctx, intent, notYetActive(scopeID, "g1")) }()
	waitForReducerRowLockWaiter(t, ctx, base, failPID, aPID)

	// 3. A updates X, closing the cycle. The detector aborts Fail's park
	// transaction, so this UPDATE must succeed; if A loses instead, the
	// victim pin failed and this run proves nothing. The pg_blocking_pids
	// poll above bounds when Fail's wait on W is seen, not when this UPDATE
	// lands; a runner stall in between is covered by the Fail backend's
	// raised 5s deadlock_timeout, not by the poll.
	if _, err := aTx.ExecContext(ctx,
		`UPDATE fact_work_items SET updated_at = updated_at WHERE work_item_id = $1`, itemID); err != nil {
		t.Fatalf("session A lost the deadlock (Fail backend %d should have): %v", failPID, err)
	}
	if err := aTx.Commit(); err != nil {
		t.Fatalf("session A commit: %v", err)
	}

	// The retried park converges: X is retrying with W present, and exactly
	// one park_transaction deadlock retry was counted.
	requireReturnsNil(t, "re-park Fail() after 40P01 retry", failed)
	state := readWaitingRow(t, ctx, base, itemID)
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("after retried re-park: status=%q waitRows=%d, want retrying/1", state.status, state.waitRows)
	}
	if got := parkDeadlockRetries(t, reader, "park_transaction"); got != 1 {
		t.Fatalf("park_transaction deadlock retries = %d, want exactly 1", got)
	}
	if got := parkDeadlockRetries(t, reader, "recheck"); got != 0 {
		t.Fatalf("recheck deadlock retries = %d, want 0", got)
	}
}

// backendPID reads the Postgres backend pid serving conn. Because the fixture
// connections cap MaxOpenConns at 1, this pid is stable for every subsequent
// statement on conn, including the one the waiter parks on.
func backendPID(t *testing.T, ctx context.Context, conn *sql.DB) int {
	t.Helper()
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("read backend pid: %v", err)
	}
	return pid
}
