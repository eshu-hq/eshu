// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12617 atomic park lock-order and real-crash proofs: a re-park Fail against an activation holding lockInflightOwnGateConsumersSQL on the same fact_work_items row converges with no 40P01/55P03 under UPDATE-first (the INSERT-first order deadlocks), a backend killed with pg_terminate_backend mid-transaction leaves the item claimed and reclaimable with no partial write, and Fail latency for a parked item is timed for base-vs-head comparison; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestReducerQueueFailParkActivationLockOrderLive drives the interleaving in
// which an INSERT-first park deadlocks with relationship activation (#12617),
// through the production ActivateResolutionGeneration and Fail.
//
// It has to be a re-park. The wait row W already exists, so the park's INSERT
// ... ON CONFLICT DO UPDATE row-locks it; a first park inserts a row no other
// snapshot can see, so activation never waits on it. The order is forced, not
// timed:
//
//  1. Activation locks the claimed row X (lockInflightOwnGateConsumersSQL) and
//     is paused before its next statement.
//  2. Fail starts and blocks behind the activation backend.
//  3. Activation runs its coarse wake, which locks W, and is paused again.
//
// UPDATE-first, Fail holds nothing at step 3: the wake takes W, skips X (still
// claimed in its snapshot) and commits; Fail then parks, and its post-commit
// re-check reopens X. INSERT-first, Fail holds W while it waits on X, the wake
// waits on W, and Postgres aborts one side with 40P01.
//
// The decoy retrying row is load-bearing. The wake joins its locking CTE to
// retrying fact_work_items rows, and Postgres locks only the rows that join
// fetches, so with no retrying row the plan need not touch W at all. The
// NOWAIT probe at step 3 fails the test if the wake did not lock W.
func TestReducerQueueFailParkActivationLockOrderLive(t *testing.T) {
	base, targetDSN := openWaitingDB(t, context.Background())
	// Canceled on every exit, which also unpauses an activation left paused by
	// a failed assertion.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock := time.Now().UTC().Truncate(time.Second)
	const (
		scopeID = "fail-park-lockorder-xw"
		itemID  = "wi-lockorder-xw"
		decoyID = "wi-lockorder-decoy"
	)
	seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, itemID, scopeID, "g1", reducer.DomainDeployableUnitCorrelation, clock)
	cause := readinessMissError{class: correlation.DeployableUnitCorrelationResolutionNotReadyFailureClass}

	// First park: W now exists, on the wait kind activation wakes.
	seedQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainDeployableUnitCorrelation)
	intent, ok, err := seedQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("seed Claim() = (%v, %v), want claimed row", ok, err)
	}
	if err := seedQ.Fail(ctx, intent, cause); err != nil {
		t.Fatalf("seed Fail() = %v", err)
	}
	if got := readWaitingRow(t, ctx, base, itemID); got.waitRows != 1 ||
		got.waitKind.String != string(reducerqueue.WaitingKindRelationshipGenerationActive) {
		t.Fatalf("first park: waitRows=%d kind=%q, want 1 %q",
			got.waitRows, got.waitKind.String, reducerqueue.WaitingKindRelationshipGenerationActive)
	}

	// Re-claim at the backstop: X is claimed again while W still exists.
	reparkClock := clock.Add(reducerqueue.WaitingBackstopDelay + time.Minute)
	failConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	failQ := newFailParkQueue(postgres.SQLDB{DB: failConn}, "repark-worker", &reparkClock, reducer.DomainDeployableUnitCorrelation)
	intent, ok, err = failQ.Claim(ctx)
	if err != nil || !ok || intent.IntentID != itemID {
		t.Fatalf("re-Claim() = (%q, %v, %v), want %s", intent.IntentID, ok, err, itemID)
	}
	seedNarrowRetryRow(t, ctx, base, decoyID, scopeID, "g0", string(reducer.DomainWorkloadMaterialization),
		correlation.WorkloadMaterializationResolutionNotReadyFailureClass, clock.Add(time.Hour))

	activationConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	failPID, activationPID := backendPID(t, ctx, failConn), backendPID(t, ctx, activationConn)
	xLocked, wakeRan := newStatementPause(), newStatementPause()
	store := pgrel.NewRelationshipStore(pausingActivationDB{
		SQLDB: postgres.SQLDB{DB: activationConn},
		pauses: map[string]*statementPause{
			wakeProducerTerminalConsumersSQL:                  xLocked,
			reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery: wakeRan,
		},
	})

	// 1. The activation locks X.
	activated := make(chan error, 1)
	go func() { activated <- store.ActivateResolutionGeneration(ctx, "g1", scopeID) }()
	xLocked.await(t, activated)
	if !probeRowLocked(t, base, "SELECT 1 FROM fact_work_items WHERE work_item_id = '"+itemID+"' FOR UPDATE NOWAIT") {
		t.Fatal("activation did not lock the claimed row; the interleaving is not forced")
	}

	// 2. The re-park blocks behind it.
	failed := make(chan error, 1)
	go func() { failed <- failQ.Fail(ctx, intent, cause) }()
	waitForReducerRowLockWaiter(t, ctx, base, failPID, activationPID)
	close(xLocked.release)

	// 3. The wake runs. The re-park must still be waiting: if it had held W,
	// the wake could get here only after Postgres aborted one of the two.
	wakeRan.await(t, activated)
	var stillWaiting bool
	if err := base.QueryRowContext(ctx, `SELECT $2::int = ANY(pg_blocking_pids($1))`,
		failPID, activationPID).Scan(&stillWaiting); err != nil {
		t.Fatalf("read failer blockers: %v", err)
	}
	if !stillWaiting {
		select {
		case err := <-failed:
			t.Fatalf("re-park Fail() returned while the activation held its locks: %v", err)
		case <-time.After(30 * time.Second):
			t.Fatal("re-park Fail stopped waiting while the activation held its locks")
		}
	}
	if !probeRowLocked(t, base, "SELECT 1 FROM reducer_waiting_items WHERE work_item_id = '"+itemID+"' FOR UPDATE NOWAIT") {
		t.Fatal("activation wake did not lock the wait row; this run cannot detect the lock-order cycle")
	}
	close(wakeRan.release)

	requireReturnsNil(t, "activation", activated)
	requireReturnsNil(t, "re-park Fail()", failed)

	// The re-park that raced the activation is not stranded: its post-commit
	// re-check saw the active generation and reopened it without spending an
	// attempt, so it is claimable at once.
	state := readWaitingRow(t, ctx, base, itemID)
	if state.status != "retrying" || state.waitRows != 0 || state.attempts != 1 {
		t.Fatalf("after re-park: status=%q waitRows=%d attempts=%d, want retrying/0/1",
			state.status, state.waitRows, state.attempts)
	}
	drainQ := newFailParkQueue(postgres.SQLDB{DB: base}, "drain-worker", &reparkClock, reducer.DomainDeployableUnitCorrelation)
	claimed, ok, err := drainQ.Claim(ctx)
	if err != nil || !ok || claimed.IntentID != itemID {
		t.Fatalf("post-activation Claim() = (%q, %v, %v), want %s", claimed.IntentID, ok, err, itemID)
	}
}

// requireReturnsNil waits for one side of an interleaving to finish cleanly.
func requireReturnsNil(t *testing.T, side string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s = %v, want nil (no 40P01/55P03)", side, err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not return", side)
	}
}

// statementPause holds a transaction just before one statement.
type statementPause struct {
	reached chan struct{}
	release chan struct{}
}

func newStatementPause() *statementPause {
	return &statementPause{reached: make(chan struct{}), release: make(chan struct{})}
}

// await blocks until the transaction reaches the paused statement, failing if
// the call that owns it returns first.
func (p *statementPause) await(t *testing.T, returned <-chan error) {
	t.Helper()
	select {
	case <-p.reached:
	case err := <-returned:
		t.Fatalf("activation returned before the paused statement: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("activation never reached the paused statement")
	}
}

// pausingActivationDB lets a test pause the production activation transaction
// between its statements, without sleeps or a product seam. pauses is keyed by
// statement text.
type pausingActivationDB struct {
	postgres.SQLDB
	pauses map[string]*statementPause
}

// Begin starts a transaction that honors the pauses.
func (d pausingActivationDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return pausingActivationTx{Transaction: tx, pauses: d.pauses}, nil
}

type pausingActivationTx struct {
	db.Transaction
	pauses map[string]*statementPause
}

// ExecContext runs one statement after its pause, if any.
func (tx pausingActivationTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx.pause(ctx, query)
	return tx.Transaction.ExecContext(ctx, query, args...)
}

// QueryContext runs one query after its pause, if any.
func (tx pausingActivationTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	tx.pause(ctx, query)
	return tx.Transaction.QueryContext(ctx, query, args...)
}

func (tx pausingActivationTx) pause(ctx context.Context, query string) {
	p, ok := tx.pauses[query]
	if !ok {
		return
	}
	close(p.reached)
	select {
	case <-p.release:
	case <-ctx.Done():
	}
}

// TestReducerQueueFailParkBackendKilledMidTransactionLive kills the
// failer's Postgres backend with pg_terminate_backend after the first
// in-transaction statement (the retry UPDATE) and before COMMIT. Unlike
// the error-injection cases in the atomic file, no deferred Rollback can
// run productively here: the server aborts the transaction, so the item
// must come back exactly as claimed — lease intact, no wait row — and a
// projector Ack plus lease-expiry reclaim must finish it.
func TestReducerQueueFailParkBackendKilledMidTransactionLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	scopeID := "fail-park-backend-killed"
	seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, "wi-backend-killed", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)

	claimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	intent, ok, err := claimQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
	}

	// Op 1 = retry UPDATE inside the transaction; kill the backend when
	// op 2 (the wait INSERT) is reached, before COMMIT.
	killedDB := &crashInjectingFailDB{inner: postgres.SQLDB{DB: base}, terminateAtOp: 2, killer: base}
	failQ := newFailParkQueue(killedDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	err = failQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
	if err == nil {
		t.Fatal("Fail() on a killed backend = nil, want the connection error")
	}
	if errors.Is(err, reducerqueue.ErrReducerClaimRejected) {
		t.Fatalf("Fail() on a killed backend = %v, must not read as a lost claim", err)
	}

	// No partial write: the server-side abort undid the retry UPDATE, so
	// the row is still claimed under worker-1's lease with no wait row.
	state := readWaitingRow(t, ctx, base, "wi-backend-killed")
	if state.status != "claimed" || state.waitRows != 0 {
		t.Fatalf("after backend kill: status=%q waitRows=%d, want claimed/0", state.status, state.waitRows)
	}

	// The projector Ack activates g1 (nothing to wake), then lease expiry
	// — 2 minutes, well inside the 10-minute backstop — lets a fresh
	// worker reclaim and ack the item.
	activatePendingGen(t, ctx, base, scopeID, "g1", &clock)
	reclaimClock := clock.Add(2 * time.Minute)
	reclaimQ := newFailParkQueue(postgres.SQLDB{DB: base}, "worker-2", &reclaimClock, reducer.DomainSQLRelationshipMaterialization)
	reclaimed, ok, err := reclaimQ.Claim(ctx)
	if err != nil || !ok || reclaimed.IntentID != "wi-backend-killed" {
		t.Fatalf("lease-expiry reclaim after backend kill = (%q, %v, %v), want wi-backend-killed", reclaimed.IntentID, ok, err)
	}
	if err := reclaimQ.Ack(ctx, reclaimed, reducercontract.Result{}); err != nil {
		t.Fatalf("Ack after reclaim: %v", err)
	}
	state = readWaitingRow(t, ctx, base, "wi-backend-killed")
	if state.status != "succeeded" || state.waitRows != 0 {
		t.Fatalf("final state = %q / %d wait rows, want succeeded / 0", state.status, state.waitRows)
	}
}

// TestReducerQueueFailParkLatencyLive times Fail() for one parked item
// over repeated claim/fail cycles on the same fixture and logs p50/p95,
// so a base-vs-head run of this test gives the #12617 No-Regression
// evidence. It asserts only that every cycle succeeds and ends parked;
// the latencies are evidence, not a gate.
func TestReducerQueueFailParkLatencyLive(t *testing.T) {
	ctx := context.Background()
	base, _ := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	scopeID := "fail-park-latency"
	seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, "wi-latency", scopeID, "g1", reducer.DomainSQLRelationshipMaterialization, clock)
	queue := newFailParkQueue(postgres.SQLDB{DB: base}, "latency-worker", &clock, reducer.DomainSQLRelationshipMaterialization)

	const warmup = 3
	const iterations = 30
	samples := make([]time.Duration, 0, iterations)
	for i := 0; i < warmup+iterations; i++ {
		intent, ok, err := queue.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("cycle %d Claim() = (%v, %v)", i, ok, err)
		}
		started := time.Now()
		if err := queue.Fail(ctx, intent, notYetActive(scopeID, "g1")); err != nil {
			t.Fatalf("cycle %d Fail() = %v", i, err)
		}
		if i >= warmup {
			samples = append(samples, time.Since(started))
		}
		clock = clock.Add(reducerqueue.WaitingBackstopDelay + time.Minute)
	}
	state := readWaitingRow(t, ctx, base, "wi-latency")
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("final state = %q / %d wait rows, want retrying / 1", state.status, state.waitRows)
	}
	slices.Sort(samples)
	p50 := samples[len(samples)/2]
	p95 := samples[(len(samples)*95-1)/100]
	t.Logf("Fail() parked-item latency over %d cycles: p50=%s p95=%s min=%s max=%s",
		len(samples), p50, p95, samples[0], samples[len(samples)-1])
}
