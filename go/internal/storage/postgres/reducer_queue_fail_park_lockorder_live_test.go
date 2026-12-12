// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12617 atomic park lock-order and real-crash proofs: a re-park Fail against an activation holding lockInflightOwnGateConsumersSQL on the same fact_work_items row converges with no 40P01/55P03 under UPDATE-first (the INSERT-first order deadlocks), a backend killed with pg_terminate_backend mid-transaction leaves the item claimed and reclaimable with no partial write, and Fail latency for a parked item is timed for base-vs-head comparison; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestReducerQueueFailParkActivationLockOrderLive is the deterministic
// two-transaction interleaving behind the #12617 UPDATE-first order:
//
//   - Tx A stands in for RelationshipStore.lockAndWake: it runs the
//     production lockInflightOwnGateConsumersSQL, taking FOR UPDATE on the
//     claimed fact_work_items row X, and holds it.
//   - A concurrent Fail re-parks X (its wait row W already exists from the
//     first park). UPDATE-first means Fail blocks on X holding nothing.
//   - Tx A then runs wakeWaitingByKey, which locks W (due FOR UPDATE) and
//     UPDATEs fact_work_items only WHERE status = 'retrying': X's visible
//     version is 'claimed', so the wake skips X without waiting on it.
//
// With the old INSERT-first order the failer locks W (INSERT ... ON
// CONFLICT DO UPDATE) and then blocks on X, while Tx A's wake blocks on W:
// Postgres aborts one side with 40P01. The interleaving is forced, not
// timed: the test waits until the failer backend is blocked on a lock
// (pg_stat_activity) before letting Tx A proceed.
func TestReducerQueueFailParkActivationLockOrderLive(t *testing.T) {
	ctx := context.Background()
	base, targetDSN := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	scopeID := "fail-park-lockorder-xw"
	seedWaitingScope(t, ctx, base, scopeID, "g0", "g1", clock)
	addOwnGateItem(t, ctx, base, "wi-lockorder-xw", scopeID, "g1", reducer.DomainDeployableUnitCorrelation, clock)

	// First park: the wait row W now exists.
	seedQ := newFailParkQueue(SQLDB{DB: base}, "worker-1", &clock, reducer.DomainDeployableUnitCorrelation)
	intent, ok, err := seedQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("seed Claim() = (%v, %v), want claimed row", ok, err)
	}
	if err := seedQ.Fail(ctx, intent, notYetActive(scopeID, "g1")); err != nil {
		t.Fatalf("seed Fail() = %v", err)
	}
	var waitKind, waitKey string
	if err := base.QueryRowContext(ctx,
		`SELECT waits_for_kind, waits_for_key::text FROM reducer_waiting_items WHERE work_item_id = $1`,
		"wi-lockorder-xw").Scan(&waitKind, &waitKey); err != nil {
		t.Fatalf("read parked wait row: %v", err)
	}

	// Re-claim at the backstop from a dedicated connection: X is claimed
	// again while W still exists, the re-park precondition.
	reparkClock := clock.Add(WaitingBackstopDelay + time.Minute)
	failConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	failQ := newFailParkQueue(SQLDB{DB: failConn}, "repark-worker", &reparkClock, reducer.DomainDeployableUnitCorrelation)
	intent, ok, err = failQ.Claim(ctx)
	if err != nil || !ok || intent.IntentID != "wi-lockorder-xw" {
		t.Fatalf("re-Claim() = (%q, %v, %v), want wi-lockorder-xw", intent.IntentID, ok, err)
	}

	// Tx A: the production in-flight consumer lock on X, held open.
	activationConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	txA, err := SQLDB{DB: activationConn}.Begin(ctx)
	if err != nil {
		t.Fatalf("begin activation stand-in: %v", err)
	}
	defer func() { _ = txA.Rollback() }()
	rows, err := txA.QueryContext(ctx, lockInflightOwnGateConsumersSQL, scopeID, "g1")
	if err != nil {
		t.Fatalf("lock in-flight consumers: %v", err)
	}
	locked := 0
	for rows.Next() {
		locked++
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		t.Fatalf("lock in-flight consumers rows: %v", rowsErr)
	}
	if locked != 1 {
		t.Fatalf("lockInflightOwnGateConsumersSQL locked %d rows, want 1 (wi-lockorder-xw)", locked)
	}

	// The failer re-parks: it must block on X (UPDATE-first) holding no
	// wait-row lock Tx A's wake could queue behind.
	failErr := make(chan error, 1)
	go func() { failErr <- failQ.Fail(ctx, intent, notYetActive(scopeID, "g1")) }()
	if awaitBlockedBackends(t, ctx, base, 1, failErr) {
		t.Fatal("failer returned without blocking on the activation's row lock; the interleaving was not forced")
	}

	// Tx A wakes: W locks at once, and the reopen UPDATE skips X because
	// its committed status is 'claimed', not 'retrying'.
	reopened, cleared, err := wakeWaitingByKey(ctx, txA, nil, WaitingWakeSiteInTx,
		WaitingWakeKind(waitKind), waitKey, reparkClock)
	if err != nil {
		t.Fatalf("activation wakeWaitingByKey = %v, want nil (no 40P01/55P03)", err)
	}
	if reopened != 0 || cleared != 0 {
		t.Fatalf("activation wake reopened=%d cleared=%d, want 0/0 while the row is claimed", reopened, cleared)
	}
	if err := txA.Commit(); err != nil {
		t.Fatalf("activation commit = %v", err)
	}

	select {
	case err := <-failErr:
		if err != nil {
			t.Fatalf("re-park Fail() = %v, want nil (no 40P01/55P03)", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("re-park Fail did not return after the activation committed")
	}

	// Deterministic end state: X re-parked on the backstop with W intact,
	// then claimable at once after the real activation.
	state := readWaitingRow(t, ctx, base, "wi-lockorder-xw")
	if state.status != "retrying" || state.waitRows != 1 {
		t.Fatalf("after re-park: status=%q waitRows=%d, want retrying/1", state.status, state.waitRows)
	}
	if !state.visibleAt.Valid || state.visibleAt.Time.Sub(reparkClock) < 9*time.Minute {
		t.Fatalf("after re-park: visible_at=%v, want ~10m backstop from %v", state.visibleAt, reparkClock)
	}
	activatePendingGen(t, ctx, base, scopeID, "g1", &reparkClock)
	drainQ := newFailParkQueue(SQLDB{DB: base}, "drain-worker", &reparkClock, reducer.DomainDeployableUnitCorrelation)
	claimed, ok, err := drainQ.Claim(ctx)
	if err != nil || !ok || claimed.IntentID != "wi-lockorder-xw" {
		t.Fatalf("post-activation Claim() = (%q, %v, %v), want wi-lockorder-xw", claimed.IntentID, ok, err)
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

	claimQ := newFailParkQueue(SQLDB{DB: base}, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	intent, ok, err := claimQ.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("Claim() = (%v, %v), want claimed row", ok, err)
	}

	// Op 1 = retry UPDATE inside the transaction; kill the backend when
	// op 2 (the wait INSERT) is reached, before COMMIT.
	killedDB := &crashInjectingFailDB{inner: SQLDB{DB: base}, terminateAtOp: 2, killer: base}
	failQ := newFailParkQueue(killedDB, "worker-1", &clock, reducer.DomainSQLRelationshipMaterialization)
	err = failQ.Fail(ctx, intent, notYetActive(scopeID, "g1"))
	if err == nil {
		t.Fatal("Fail() on a killed backend = nil, want the connection error")
	}
	if errors.Is(err, ErrReducerClaimRejected) {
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
	reclaimQ := newFailParkQueue(SQLDB{DB: base}, "worker-2", &reclaimClock, reducer.DomainSQLRelationshipMaterialization)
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
	queue := newFailParkQueue(SQLDB{DB: base}, "latency-worker", &clock, reducer.DomainSQLRelationshipMaterialization)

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
		clock = clock.Add(WaitingBackstopDelay + time.Minute)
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
