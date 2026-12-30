// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11250 winners-watermark park/commit interleave and contention proofs: keyed, sharded (shard 0 and advancing non-zero shard), and full-rebuild resweeps reopen waits parked between the in-tx wake and commit without the audit or backstop, in all orders, with zero 40P01 under concurrency; disposable database per test; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// holdBeforeCommitDB wraps a real postgres.SQLDB so a test can pause the exact
// provider transaction that executed a waiting-wake query immediately before
// its real PostgreSQL Commit. Every SQL statement runs against live Postgres
// with real MVCC, snapshots, and locks.
type holdBeforeCommitDB struct {
	postgres.SQLDB
	onBeforeCommit func()
}

func (d holdBeforeCommitDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &holdBeforeCommitTx{Transaction: tx, onBeforeCommit: d.onBeforeCommit}, nil
}

type holdBeforeCommitTx struct {
	db.Transaction
	onBeforeCommit func()
	sawWake        bool
}

func (t *holdBeforeCommitTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if isWaitingWakeStatement(query) {
		t.sawWake = true
	}
	return t.Transaction.QueryContext(ctx, query, args...)
}

func (t *holdBeforeCommitTx) Commit() error {
	if t.sawWake && t.onBeforeCommit != nil {
		t.onBeforeCommit()
	}
	return t.Transaction.Commit()
}

func isWaitingWakeStatement(query string) bool {
	return query == reducerqueue.WakeWinnersWatermarkQuery ||
		query == reducerqueue.ReopenWaitingRowsQuery ||
		query == reducerqueue.WakeNarrowedCorpusWaitsForScopeQuery
}

// newCommitHold returns a hook for holdBeforeCommitDB plus channels to wait
// until the provider transaction reaches Commit and to release it.
func newCommitHold(t *testing.T) (hook func(), reached <-chan struct{}, release func()) {
	t.Helper()
	reachedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var reachedOnce, releaseOnce sync.Once
	hook = func() {
		reachedOnce.Do(func() { close(reachedCh) })
		<-releaseCh
	}
	release = func() {
		releaseOnce.Do(func() { close(releaseCh) })
	}
	t.Cleanup(release)
	return hook, reachedCh, release
}

// seedShardedWinnersWatermarks seeds all SupplyChainImpactWinnersShardCount
// shard watermark rows at baseAt, optionally setting one shard older so that
// advancing that shard raises the global MIN watermark.
func seedShardedWinnersWatermarks(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	baseAt time.Time,
	laggingShard int,
	lagAt time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `DELETE FROM supply_chain_impact_winners_materialization`); err != nil {
		t.Fatalf("clear winners materialization: %v", err)
	}
	for shard := range supplywinners.SupplyChainImpactWinnersShardCount {
		at := baseAt
		if shard == laggingShard {
			at = lagAt
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, shard_count, materialized_at)
VALUES (1, $1, $2, $3)`, shard, supplywinners.SupplyChainImpactWinnersShardCount, at); err != nil {
			t.Fatalf("seed shard %d watermark: %v", shard, err)
		}
	}
}

func requireWinnersWaiterWoken(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	waiterID string,
	wantWatermark time.Time,
) {
	t.Helper()
	got := readWaitingRow(t, ctx, database, waiterID)
	if got.waitRows != 0 {
		t.Fatalf("waiter %s still parked (wait rows = %d, visible_at = %v): winners wake was lost and only audit/backstop can reopen it (#11250)",
			waiterID, got.waitRows, got.visibleAt.Time)
	}
	if got.status != "retrying" && got.status != "claimed" {
		t.Fatalf("waiter %s status = %q, want retrying or claimed", waiterID, got.status)
	}
	if got.attempts != 1 {
		t.Fatalf("waiter %s attempt_count = %d, want 1 (non-counting wait)", waiterID, got.attempts)
	}
	if got.status == "retrying" {
		clock := time.Now().UTC().Add(time.Second)
		_, reclaimed := claimWaitingRow(t, ctx, database, &clock, reducercontract.DomainAdvisoryGroupProjection)
		if reclaimed.IntentID != waiterID {
			t.Fatalf("reclaimed %q, want %q", reclaimed.IntentID, waiterID)
		}
		if reclaimed.CycleStartedAt.After(wantWatermark) {
			t.Fatalf("reclaimed cycle start %v is past waking watermark %v", reclaimed.CycleStartedAt, wantWatermark)
		}
		if !winnersSatisfactionForClaimed(t, ctx, database, reclaimed) {
			t.Fatalf("woken waiter %s not satisfied at watermark %v", waiterID, wantWatermark)
		}
	}
}

func runWinnersInterleaveCase(
	t *testing.T,
	name string,
	seedWatermark func(t *testing.T, ctx context.Context, database *sql.DB, stale time.Time),
	runProvider func(ctx context.Context, store supplywinners.SupplyChainImpactWinnersStore) (time.Time, error),
) {
	t.Helper()
	ctx := context.Background()

	t.Run(name+"/held_window", func(t *testing.T) {
		base, targetDSN := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "win-held-"+name, "win-held-g1", "win-held-waiter"
		seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducercontract.DomainAdvisoryGroupProjection, clock)
		seedWatermark(t, ctx, base, clock.Add(-time.Minute))

		// Claim the waiter before holding the provider so Fail runs cleanly
		// inside the open provider window.
		waiterDB := pingedFairnessDB(t, ctx, targetDSN)
		waiterQ, intent := claimWaitingRow(t, ctx, waiterDB, &clock, reducercontract.DomainAdvisoryGroupProjection)

		hook, reached, release := newCommitHold(t)
		providerDB := pingedFairnessDB(t, ctx, targetDSN)
		store := supplywinners.NewSupplyChainImpactWinnersStore(holdBeforeCommitDB{
			SQLDB:          postgres.SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		type res struct {
			wm  time.Time
			err error
		}
		done := make(chan res, 1)
		go func() {
			wm, err := runProvider(ctx, store)
			done <- res{wm: wm, err: err}
		}()

		select {
		case <-reached:
		case r := <-done:
			t.Fatalf("provider finished before reaching commit hold: wm=%v err=%v", r.wm, r.err)
		case <-time.After(30 * time.Second):
			t.Fatal("provider never reached commit hold")
		}

		// Park inside the window: provider's in-tx wake already ran, and the
		// new watermark is uncommitted, so the park re-check sees the stale watermark.
		if err := waiterQ.Fail(ctx, intent, winnersWatermarkTestCause{
			watermark: clock.Add(-time.Minute),
			required:  intent.EnqueuedAt,
		}); err != nil {
			t.Fatalf("park inside window: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("wait rows inside window = %d, want 1 (parked)", got.waitRows)
		}

		release()
		var providerRes res
		select {
		case providerRes = <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("provider did not finish after release")
		}
		if providerRes.err != nil {
			t.Fatalf("provider error: %v", providerRes.err)
		}
		requireWinnersWaiterWoken(t, ctx, base, waiterID, providerRes.wm)
	})

	t.Run(name+"/park_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "win-pf-"+name, "win-pf-g1", "win-pf-waiter"
		seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducercontract.DomainAdvisoryGroupProjection, clock)
		seedWatermark(t, ctx, base, clock.Add(-time.Minute))

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducercontract.DomainAdvisoryGroupProjection)
		if err := waiterQ.Fail(ctx, intent, winnersWatermarkTestCause{
			watermark: clock.Add(-time.Minute),
			required:  intent.EnqueuedAt,
		}); err != nil {
			t.Fatalf("park first: %v", err)
		}
		if got := readWaitingRow(t, ctx, base, waiterID); got.waitRows != 1 {
			t.Fatalf("wait rows after park = %d, want 1", got.waitRows)
		}

		store := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: base})
		wm, err := runProvider(ctx, store)
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		requireWinnersWaiterWoken(t, ctx, base, waiterID, wm)
	})

	t.Run(name+"/provider_first", func(t *testing.T) {
		base, _ := openWaitingDB(t, ctx)
		clock := time.Now().UTC().Truncate(time.Second)
		scopeID, genID, waiterID := "win-prf-"+name, "win-prf-g1", "win-prf-waiter"
		seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
		addOwnGateItem(t, ctx, base, waiterID, scopeID, genID, reducercontract.DomainAdvisoryGroupProjection, clock)
		seedWatermark(t, ctx, base, clock.Add(-time.Minute))

		waiterQ, intent := claimWaitingRow(t, ctx, base, &clock, reducercontract.DomainAdvisoryGroupProjection)
		store := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: base})
		wm, err := runProvider(ctx, store)
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		if err := waiterQ.Fail(ctx, intent, winnersWatermarkTestCause{
			watermark: clock.Add(-time.Minute),
			required:  intent.EnqueuedAt,
		}); err != nil {
			t.Fatalf("park after provider commit: %v", err)
		}
		requireWinnersWaiterWoken(t, ctx, base, waiterID, wm)
	})
}

// TestWaitingWinnersKeyedParkInterleaveLive proves ResweepWinnersKeyed reopens
// a winners_watermark wait parked in its open transaction window, plus both
// unheld orders (#11250).
func TestWaitingWinnersKeyedParkInterleaveLive(t *testing.T) {
	runWinnersInterleaveCase(t, "keyed", seedWinnersWatermark,
		func(ctx context.Context, store supplywinners.SupplyChainImpactWinnersStore) (time.Time, error) {
			res, err := store.ResweepWinnersKeyed(ctx)
			if err != nil {
				return time.Time{}, err
			}
			if res.Skipped {
				return time.Time{}, fmt.Errorf("unexpected skipped keyed tick")
			}
			return res.Watermark, nil
		},
	)
}

// TestWaitingWinnersShardedParkInterleaveLive proves ResweepWinnersKeyedShard
// reopens a winners_watermark wait parked in its open transaction window for
// both shard 0 and a non-zero shard that advances the global MIN watermark
// (#11250, #11940).
func TestWaitingWinnersShardedParkInterleaveLive(t *testing.T) {
	runWinnersInterleaveCase(t, "shard0",
		func(t *testing.T, ctx context.Context, database *sql.DB, stale time.Time) {
			// Shards 1..15 are already ahead; shard 0 is lagging so shard 0's
			// tick raises the global MIN watermark past the waiter's enqueue time.
			seedShardedWinnersWatermarks(t, ctx, database, time.Now().UTC().Add(time.Minute), 0, stale)
		},
		func(ctx context.Context, store supplywinners.SupplyChainImpactWinnersStore) (time.Time, error) {
			res, err := store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount).
				ResweepWinnersKeyedShard(ctx, 0, supplywinners.SupplyChainImpactWinnersShardCount)
			if err != nil {
				return time.Time{}, err
			}
			if res.Skipped {
				return time.Time{}, fmt.Errorf("unexpected skipped shard 0 tick")
			}
			return res.Watermark, nil
		},
	)

	runWinnersInterleaveCase(t, "shard3_advancing",
		func(t *testing.T, ctx context.Context, database *sql.DB, stale time.Time) {
			// Shards != 3 are ahead; shard 3 is the global MIN lagging shard.
			seedShardedWinnersWatermarks(t, ctx, database, time.Now().UTC().Add(time.Minute), 3, stale)
		},
		func(ctx context.Context, store supplywinners.SupplyChainImpactWinnersStore) (time.Time, error) {
			res, err := store.WithShardCount(supplywinners.SupplyChainImpactWinnersShardCount).
				ResweepWinnersKeyedShard(ctx, 3, supplywinners.SupplyChainImpactWinnersShardCount)
			if err != nil {
				return time.Time{}, err
			}
			if res.Skipped {
				return time.Time{}, fmt.Errorf("unexpected skipped shard 3 tick")
			}
			return res.Watermark, nil
		},
	)
}

// TestWaitingWinnersFullRebuildParkInterleaveLive proves ResweepWinners
// (single-transaction resweepFull) reopens a winners_watermark wait parked in
// its open transaction window, plus both unheld orders (#11250).
func TestWaitingWinnersFullRebuildParkInterleaveLive(t *testing.T) {
	runWinnersInterleaveCase(t, "full_rebuild", seedWinnersWatermark,
		func(ctx context.Context, store supplywinners.SupplyChainImpactWinnersStore) (time.Time, error) {
			res, err := store.ResweepWinners(ctx)
			if err != nil {
				return time.Time{}, err
			}
			if res.Skipped {
				return time.Time{}, fmt.Errorf("unexpected skipped full rebuild")
			}
			return res.Watermark, nil
		},
	)
}

// TestWaitingWinnersParkContentionLive runs concurrent winners_watermark parks
// inside and across a held keyed tick commit alongside reducer claims and the
// waiting audit, requiring zero 40P01 deadlocks and zero stranded waiters
// (#11250).
func TestWaitingWinnersParkContentionLive(t *testing.T) {
	ctx := context.Background()
	for _, auditThroughout := range []bool{false, true} {
		name := "seeded"
		if auditThroughout {
			name = "audit_throughout"
		}
		t.Run(name, func(t *testing.T) {
			runWinnersParkContentionRound(t, ctx, "win-contend-"+name, auditThroughout)
		})
	}
}

func runWinnersParkContentionRound(t *testing.T, ctx context.Context, scopeID string, auditThroughout bool) {
	base, targetDSN := openWaitingDB(t, ctx)
	clock := time.Now().UTC().Truncate(time.Second)
	genID := scopeID + "-g1"
	seedOwnGateScope(t, ctx, base, scopeID, genID, clock)
	seedWinnersWatermark(t, ctx, base, clock.Add(-time.Minute))

	const waiterCount = 8
	waiters := make([]reducercontract.Intent, 0, waiterCount)
	seedClaimDB := pingedFairnessDB(t, ctx, targetDSN)
	seedQ := newOwnGateQueue(seedClaimDB, &clock, reducercontract.DomainAdvisoryGroupProjection)
	for i := range waiterCount {
		id := fmt.Sprintf("%s-waiter-%d", scopeID, i)
		addOwnGateItem(t, ctx, base, id, scopeID, genID, reducercontract.DomainAdvisoryGroupProjection, clock)
		intent, ok, err := seedQ.Claim(ctx)
		if err != nil || !ok || intent.IntentID != id {
			t.Fatalf("claim waiter %s: got %q ok=%v err=%v", id, intent.IntentID, ok, err)
		}
		waiters = append(waiters, intent)
	}

	deadlocksBefore := databaseDeadlocks(t, ctx, base)
	errs := &contentionErrors{}

	parkQueues := make(map[string]reducerqueue.ReducerQueue, len(waiters))
	for _, intent := range waiters {
		parkQueues[intent.IntentID] = newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, reducercontract.DomainAdvisoryGroupProjection)
	}
	claimQ := newOwnGateQueue(pingedFairnessDB(t, ctx, targetDSN), &clock, reducercontract.DomainAdvisoryGroupProjection)
	auditDB := postgres.SQLDB{DB: pingedFairnessDB(t, ctx, targetDSN)}
	providerDB := pingedFairnessDB(t, ctx, targetDSN)

	park := func(wg *sync.WaitGroup, intent reducercontract.Intent) {
		queue := parkQueues[intent.IntentID]
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs.add("park "+intent.IntentID, queue.Fail(ctx, intent, winnersWatermarkTestCause{
				watermark: clock.Add(-time.Minute),
				required:  intent.EnqueuedAt,
			}))
		}()
	}

	hook, reached, release := newCommitHold(t)
	providerDone := make(chan error, 1)
	go func() {
		store := supplywinners.NewSupplyChainImpactWinnersStore(holdBeforeCommitDB{
			SQLDB:          postgres.SQLDB{DB: providerDB},
			onBeforeCommit: hook,
		})
		_, err := store.ResweepWinnersKeyed(ctx)
		providerDone <- err
	}()
	select {
	case <-reached:
	case err := <-providerDone:
		t.Fatalf("keyed tick finished before commit hold: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("keyed tick never reached commit hold")
	}

	stopLoops := make(chan struct{})
	var loops sync.WaitGroup
	var claims atomic.Int64
	ackContentionLoop(&loops, stopLoops, errs, "reducer claim", func() error {
		_, ok, err := claimQ.Claim(ctx)
		if ok {
			claims.Add(1)
		}
		return err
	})
	stopAudit := make(chan struct{})
	var audit sync.WaitGroup
	ackContentionLoop(&audit, stopAudit, errs, "audit", func() error {
		_, _, _, err := reducerqueue.AuditWaitingItems(ctx, auditDB, nil, time.Now().UTC(), reducerqueue.DefaultWaitingAuditInterval, 100)
		return err
	})

	split := waiterCount
	if auditThroughout {
		split = waiterCount / 2
	}
	var inWindow sync.WaitGroup
	for _, intent := range waiters[:split] {
		park(&inWindow, intent)
	}
	inWindow.Wait()
	if !auditThroughout {
		close(stopAudit)
		audit.Wait()
	}

	var acrossCommit sync.WaitGroup
	for _, intent := range waiters[split:] {
		park(&acrossCommit, intent)
	}
	release()
	select {
	case err := <-providerDone:
		if err != nil {
			t.Fatalf("keyed tick: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("keyed tick never committed after release")
	}
	acrossCommit.Wait()
	if auditThroughout {
		close(stopAudit)
		audit.Wait()
	}
	close(stopLoops)
	loops.Wait()

	msgs, deadlocks := ackContentionSnapshot(errs)
	if deadlocks != 0 {
		t.Errorf("%d 40P01 under contention: %q", deadlocks, msgs)
	}
	for _, msg := range msgs {
		if !strings.Contains(msg, advisorygroup.WinnersWatermarkNotReadyFailureClass) {
			t.Errorf("concurrent step failed: %s", msg)
		}
	}
	for _, intent := range waiters {
		got := readWaitingRow(t, ctx, base, intent.IntentID)
		if got.waitRows != 0 {
			t.Errorf("waiter %s still parked after winners tick committed (status %q, visible_at %v): lost wake (#11250)",
				intent.IntentID, got.status, got.visibleAt.Time)
		}
		if got.attempts != 1 {
			t.Errorf("waiter %s attempt_count = %d, want 1", intent.IntentID, got.attempts)
		}
	}
	reopened, _, _, err := reducerqueue.AuditWaitingItems(ctx, postgres.SQLDB{DB: base}, nil, time.Now().UTC(), reducerqueue.DefaultWaitingAuditInterval, 100)
	if err != nil {
		t.Fatalf("final audit: %v", err)
	}
	if reopened != 0 {
		t.Errorf("final audit reopened %d waits, want 0", reopened)
	}
	requireNoNewDeadlocks(t, ctx, base, deadlocksBefore)
	t.Logf("round %s: %d reducer claims of woken winners waiters", scopeID, claims.Load())
}
