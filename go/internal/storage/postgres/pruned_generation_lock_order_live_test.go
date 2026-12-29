// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8261 generation retention lock order: a real PruneSupersededGenerations pass over a pruned generation's dead letters races the standalone stale-generation sweep and the scoped and stage-only recovery replays through a held middle row in both start orders and completes (main: 6 of 6 40P01 in the FK cascade delete), 150 rounds of the pass, a sweep and both replays give 0 x 40P01 and prune every row (main: 14 x 40P01), and a row replayed before the pass's lock step is still pruned; isolated schemas; about 70-90 s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// retentionCascadeIDs are the pruned generation's reducer rows, in
// work_item_id COLLATE "C" order. updated_at and visible_at run backwards
// against that order.
var retentionCascadeIDs = []string{"rt-w0", "rt-w1", "rt-w2"}

// retentionCascadeDeferWithin bounds a contended pass. Since #12049 the
// pass's work-row lock (statements.LockAndRecheckCandidateWork) is FOR
// UPDATE NOWAIT: a held row raises 55P03 at once, so the pass returns
// without waiting on the holder.
const retentionCascadeDeferWithin = 30 * time.Second

// retentionCascadeOutcome is one production retention pass over rt-g1 and
// what its work-row lock step did.
type retentionCascadeOutcome struct {
	pruned int
	// workLockRuns counts LockAndRecheckCandidateWork statements the pass ran.
	workLockRuns int
	// workLockBusy counts those that hit 55P03 on a held work row.
	workLockBusy int
}

// deferred reports a pass that reached its work-row lock, met a held row,
// and left the generation (#12049): the only way a contended pass may prune
// nothing.
func (o retentionCascadeOutcome) deferred() bool {
	return o.pruned == 0 && o.workLockRuns > 0 && o.workLockBusy > 0
}

// verdict returns an error unless the pass pruned rt-g1 without meeting a
// held work row, or deferred on one (allowDefer).
func (o retentionCascadeOutcome) verdict(allowDefer bool) error {
	switch {
	case o.pruned == 1 && o.workLockRuns == 1 && o.workLockBusy == 0:
		return nil
	case allowDefer && o.deferred():
		return nil
	default:
		return fmt.Errorf("retention pass pruned %d generations, work-row lock ran %d and hit 55P03 %d times; want 1 pruned (rt-g1) or, under contention, a NOWAIT deferral",
			o.pruned, o.workLockRuns, o.workLockBusy)
	}
}

// runRetentionCascadePass runs one production retention pass
// (PruneSupersededGenerations). Only the superseded generation rt-g1 is
// eligible: every background generation is active. The pass's FK cascade
// delete of rt-g1 removes its fact_work_items rows; the work-row lock step
// before it (LockAndRecheckCandidateWork, NOWAIT since #12049) locks them
// in work_item_id COLLATE "C" order (#8261). beforeWorkLock, when set, runs
// between the targeted re-lock and that lock step.
func runRetentionCascadePass(ctx context.Context, database *sql.DB, beforeWorkLock func()) (retentionCascadeOutcome, error) {
	var outcome retentionCascadeOutcome
	store := generation.NewGenerationRetentionStore(workLockProbeDB{SQLDB: SQLDB{DB: database}, outcome: &outcome})
	store.BeforeWorkLockRecheck = beforeWorkLock
	result, err := store.PruneSupersededGenerations(ctx, generation.GenerationRetentionPolicy{
		MinSupersededGenerations: 0,
		MaxSupersededAge:         7 * 24 * time.Hour,
		BatchGenerationLimit:     10,
		BatchRowLimit:            100000,
		PolicyScope:              "global",
		PolicyRevision:           "8261-cascade-lock-order",
	})
	outcome.pruned = result.GenerationsPruned
	return outcome, err
}

// workLockProbeDB is SQLDB with a Begin that records what the pass's
// LockAndRecheckCandidateWork statements returned. The store asserts only
// db.Beginner on its database, so the probe changes no other path.
type workLockProbeDB struct {
	SQLDB
	outcome *retentionCascadeOutcome
}

// Begin opens the pass transaction and wraps it in the probe.
func (d workLockProbeDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return workLockProbeTx{Transaction: tx, outcome: d.outcome}, nil
}

type workLockProbeTx struct {
	db.Transaction
	outcome *retentionCascadeOutcome
}

// QueryContext counts each relock work-row lock statement and whether it hit
// 55P03, at execution or on the cursor. It matches the statement exactly:
// the chunk predrain's FOR NO KEY UPDATE mirror shares its marker prefix.
func (tx workLockProbeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := tx.Transaction.QueryContext(ctx, query, args...)
	if query != statements.LockAndRecheckCandidateWork {
		return rows, err
	}
	tx.outcome.workLockRuns++
	if err != nil {
		if coordination.IsLockNotAvailable(err) {
			tx.outcome.workLockBusy++
		}
		return rows, err
	}
	return &workLockProbeRows{Rows: rows, outcome: tx.outcome}, nil
}

type workLockProbeRows struct {
	db.Rows
	outcome *retentionCascadeOutcome
	counted bool
}

// Err counts a 55P03 the cursor reports, once per statement.
func (r *workLockProbeRows) Err() error {
	err := r.Rows.Err()
	if !r.counted && coordination.IsLockNotAvailable(err) {
		r.counted = true
		r.outcome.workLockBusy++
	}
	return err
}

// retentionCascadeLocker runs one pass as a stress-round locker: it must
// prune rt-g1 or defer on a held work row, and reports the outcome.
func retentionCascadeLocker(record *retentionCascadeOutcome) func(context.Context, *sql.DB) ([]string, error) {
	return func(ctx context.Context, database *sql.DB) ([]string, error) {
		outcome, err := runRetentionCascadePass(ctx, database, nil)
		*record = outcome
		if err != nil {
			return nil, err
		}
		return nil, outcome.verdict(true)
	}
}

// TestRetentionCascadeHeldRowRaceLive races retention's FK-cascade delete of
// a pruned generation's work rows against the ordered lockers that can hold
// the same rows (#8261): the standalone stale-generation sweep (an older
// generation's dead letters under a newer active generation) and the
// recovery replays (dead letters of any generation). Each pair runs in
// both start orders through the held middle row. Since #12049 retention
// never queues on a held work row: its NOWAIT lock step defers the
// generation whole (55P03, nothing deleted, no error), the replays queue on
// the holder and the SKIP LOCKED sweep (#10863) completes around it. Once
// the holder releases, the next pass prunes every target row.
func TestRetentionCascadeHeldRowRaceLive(t *testing.T) {
	f := openUnorderedLockerFixture(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f.seedLockerScope(t, ctx, "rt", "rt-g2")

	others := []struct {
		name   string
		locker func(context.Context, *sql.DB) ([]string, error)
		waits  bool
	}{
		{name: "stale sweep", locker: staleSweepLocker},
		{name: "scoped replay", locker: recoveryReplayLocker(recovery.ReplayFilter{Stage: recovery.StageReducer, ScopeIDs: []string{"rt"}}), waits: true},
		{name: "stage-only replay", locker: recoveryReplayLocker(recovery.ReplayFilter{Stage: recovery.StageReducer}), waits: true},
	}
	for _, other := range others {
		for _, retentionFirst := range []bool{true, false} {
			name := other.name + "/retention second"
			if retentionFirst {
				name = other.name + "/retention first"
			}
			t.Run(name, func(t *testing.T) {
				f.seedRetentionGeneration(t, ctx, retentionCascadeIDs)
				t.Logf("cascade scans fact_work_items via %v", factWorkItemsScans(t, ctx, f.base,
					`DELETE FROM ONLY fact_work_items WHERE $1 OPERATOR(pg_catalog.=) generation_id`, "rt-g1"))
				f.heldRowRetentionPair(t, ctx, retentionCascadeIDs[1], other.name, other.locker, other.waits, retentionFirst)
				if left := f.workStatuses(t, ctx, retentionCascadeIDs); len(left) != 0 {
					t.Errorf("rows left after the prune: %v", left)
				}
			})
		}
	}
}

// heldRowRetentionPair races one retention pass against other through held.
// The pass must return within retentionCascadeDeferWithin, deferred by its
// NOWAIT lock step with every row intact; other must queue on the holder
// (waits) or complete around it (the SKIP LOCKED sweep). After the holder
// releases, other must finish and a second pass must prune rt-g1. Any error
// (a 40P01 above all) fails the test.
func (f *lockOrderFixture) heldRowRetentionPair(
	t *testing.T, ctx context.Context, held, otherName string,
	other func(context.Context, *sql.DB) ([]string, error), waits, retentionFirst bool,
) {
	t.Helper()
	holder := f.session(t)
	tx, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	var locked string
	if err := tx.QueryRowContext(ctx, `SELECT work_item_id FROM fact_work_items WHERE work_item_id = $1 FOR UPDATE`, held).Scan(&locked); err != nil {
		t.Fatalf("hold %s: %v", held, err)
	}
	retentionDB, otherDB := f.session(t), f.session(t)
	pidOther := lockOrderBackendPID(t, ctx, otherDB)
	runDeferredPass := func() {
		t.Helper()
		run := make(chan struct{})
		var outcome retentionCascadeOutcome
		var passErr error
		go func() {
			defer close(run)
			outcome, passErr = runRetentionCascadePass(ctx, retentionDB, nil)
		}()
		select {
		case <-run:
		case <-time.After(retentionCascadeDeferWithin):
			t.Fatalf("retention pass did not return around held %s; its NOWAIT work-row lock must not wait", held)
		}
		if passErr != nil {
			t.Fatalf("contended retention pass: %v (40P01=%t)", passErr, isDeadlock(passErr))
		}
		if !outcome.deferred() {
			t.Fatalf("contended retention pass: %+v, want a NOWAIT deferral (pruned 0, work-row lock hit 55P03)", outcome)
		}
		if left := f.workStatuses(t, ctx, retentionCascadeIDs); len(left) != len(retentionCascadeIDs) {
			t.Fatalf("deferred retention pass left %d of %d rows (%v), want all: a deferral deletes nothing",
				len(left), len(retentionCascadeIDs), left)
		}
	}
	var otherResult lockOrderReplayResult
	var otherRun lockOrderReplay
	startOther := func() {
		t.Helper()
		otherRun = startLocker(ctx, otherDB, other)
		if waits {
			waitBlocked(t, ctx, f.base, pidOther)
			return
		}
		select {
		case otherResult = <-otherRun.done:
			otherRun = lockOrderReplay{}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s did not complete around the held row; SKIP LOCKED must not wait", otherName)
		}
	}
	if retentionFirst {
		runDeferredPass()
		startOther()
	} else {
		startOther()
		runDeferredPass()
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("release %s: %v", held, err)
	}
	if otherRun.done != nil {
		otherResult = otherRun.wait()
	}
	if otherResult.err != nil {
		t.Errorf("%s: %v (40P01=%t)", otherName, otherResult.err, isDeadlock(otherResult.err))
	}
	settled, err := runRetentionCascadePass(ctx, retentionDB, nil)
	if err != nil {
		t.Fatalf("retention pass after release: %v (40P01=%t)", err, isDeadlock(err))
	}
	if err := settled.verdict(false); err != nil {
		t.Fatalf("retention pass after release: %v", err)
	}
	t.Logf("retention first %t through %s against %s: deferred, then pruned once released", retentionFirst, held, otherName)
}

// seedRetentionGeneration (re)creates the superseded generation rt-g1 with
// one dead-lettered reducer row per id, under the active generation rt-g2.
// The rows are inserted in reverse id order and their updated_at runs
// backwards against the id order, so neither a heap scan nor an index
// ordered by updated_at DESC visits them in work_item_id order.
func (f *lockOrderFixture) seedRetentionGeneration(t *testing.T, ctx context.Context, ids []string) {
	t.Helper()
	lockOrderExec(t, ctx, f.base, `DELETE FROM scope_generations WHERE scope_id = 'rt'`)
	f.seedLockerGeneration(t, ctx, "rt", "rt-g1", "superseded", -2*time.Hour)
	f.seedLockerGeneration(t, ctx, "rt", "rt-g2", "active", 0)
	for i := len(ids) - 1; i >= 0; i-- {
		f.seedLockerWork(t, ctx, ids[i], "rt", "rt-g1", "reducer", "dead_letter", -time.Duration(i)*time.Second)
	}
	f.analyzeLockerTables(t, ctx)
}

// TestRetentionCascadeDeletesRowChangedBeforeItsLockLive pins that
// retention's ordered work-row lock (#8261) selects by generation only,
// exactly the rows the cascade deletes, whatever their status. A replay
// (dead_letter to pending) that commits after the targeted re-lock and
// before the lock step leaves the superseded generation prunable (pending
// protects only the failed class, #12049), so that same pass deletes every
// row. A replay still uncommitted at the lock step makes the NOWAIT lock
// defer the generation whole (#12049); after it commits, the next pass
// deletes every row.
func TestRetentionCascadeDeletesRowChangedBeforeItsLockLive(t *testing.T) {
	f := openUnorderedLockerFixture(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f.seedLockerScope(t, ctx, "rt", "rt-g2")
	const replay = `UPDATE fact_work_items SET status = 'pending' WHERE work_item_id = $1`

	t.Run("replay committed before the lock step", func(t *testing.T) {
		f.seedRetentionGeneration(t, ctx, retentionCascadeIDs)
		var replayErr error
		replayed := false
		outcome, err := runRetentionCascadePass(ctx, f.session(t), func() {
			if replayed {
				return
			}
			replayed = true
			_, replayErr = f.base.ExecContext(ctx, replay, retentionCascadeIDs[0])
		})
		if replayErr != nil {
			t.Fatalf("replay before the lock step: %v", replayErr)
		}
		if !replayed {
			t.Fatal("the pass never reached its work-row lock step")
		}
		if err != nil {
			t.Fatalf("retention pass: %v (40P01=%t)", err, isDeadlock(err))
		}
		if err := outcome.verdict(false); err != nil {
			t.Fatalf("retention pass: %v", err)
		}
		if left := f.workStatuses(t, ctx, retentionCascadeIDs); len(left) != 0 {
			t.Errorf("rows left after the prune: %v", left)
		}
	})

	t.Run("replay held across the lock step", func(t *testing.T) {
		f.seedRetentionGeneration(t, ctx, retentionCascadeIDs)
		x := f.session(t)
		tx, err := x.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin X: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, replay, retentionCascadeIDs[0]); err != nil {
			t.Fatalf("X replay: %v", err)
		}
		y := f.session(t)
		outcome, err := runRetentionCascadePass(ctx, y, nil)
		if err != nil {
			t.Fatalf("contended retention pass: %v (40P01=%t)", err, isDeadlock(err))
		}
		if !outcome.deferred() {
			t.Fatalf("contended retention pass: %+v, want a NOWAIT deferral (pruned 0, work-row lock hit 55P03)", outcome)
		}
		if left := f.workStatuses(t, ctx, retentionCascadeIDs); len(left) != len(retentionCascadeIDs) {
			t.Fatalf("deferred retention pass left %d of %d rows (%v), want all", len(left), len(retentionCascadeIDs), left)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("X commit: %v", err)
		}
		settled, err := runRetentionCascadePass(ctx, y, nil)
		if err != nil {
			t.Fatalf("retention pass after X commits: %v (40P01=%t)", err, isDeadlock(err))
		}
		if err := settled.verdict(false); err != nil {
			t.Fatalf("retention pass after X commits: %v", err)
		}
		if left := f.workStatuses(t, ctx, retentionCascadeIDs); len(left) != 0 {
			t.Errorf("rows left after the prune: %v", left)
		}
	})
}

// TestRetentionCascadeConcurrentWithSweepAndReplaysNeverDeadlockLive runs a
// retention pass, a standalone stale-generation sweep pass, a scoped and a
// stage-only recovery replay concurrently over a pruned generation's 18
// dead letters for lockOrderRounds rounds (#8261). No locker may hit 40P01
// or any other error. Each round's pass must prune the generation or, when
// a concurrent locker holds one of its rows, defer it whole through its
// NOWAIT lock step (#12049); a deferred round's next uncontended pass must
// prune it. Every round must end with none of its rows left, and at least
// retentionCascadeMinRacedPrunes rounds must prune while the other lockers
// run, so the cascade delete really races them.
func TestRetentionCascadeConcurrentWithSweepAndReplaysNeverDeadlockLive(t *testing.T) {
	f := openUnorderedLockerFixture(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	f.seedLockerScope(t, ctx, "rt", "rt-g2")
	ids := make([]string, 0, 18)
	for i := 0; i < 18; i++ {
		ids = append(ids, fmt.Sprintf("rt-w%02d", i))
	}
	f.installSleepTrigger(t, ctx)
	reset := func() {
		lockOrderExec(t, ctx, f.base, `DELETE FROM scope_generations WHERE scope_id = 'rt'`)
		f.seedLockerGeneration(t, ctx, "rt", "rt-g1", "superseded", -2*time.Hour)
		f.seedLockerGeneration(t, ctx, "rt", "rt-g2", "active", 0)
		for i := len(ids) - 1; i >= 0; i-- {
			f.seedLockerWork(t, ctx, ids[i], "rt", "rt-g1", "reducer", "dead_letter", -time.Duration(i)*time.Second)
		}
	}
	reset()
	f.analyzeLockerTables(t, ctx)
	var round retentionCascadeOutcome
	racedPrunes, deferrals := 0, 0
	check := func([]lockOrderReplayResult) string {
		if round.deferred() {
			deferrals++
			settled, err := runRetentionCascadePass(ctx, f.base, nil)
			if err != nil {
				return fmt.Sprintf("pass after a deferral: %v (40P01=%t)", err, isDeadlock(err))
			}
			if err := settled.verdict(false); err != nil {
				return fmt.Sprintf("pass after a deferral: %v", err)
			}
		} else if round.pruned == 1 {
			racedPrunes++
		}
		if left := f.workStatuses(t, ctx, ids); len(left) != 0 {
			return fmt.Sprintf("%d rows left after the prune", len(left))
		}
		return ""
	}
	f.stressLockers(t, ctx, reset, check, []namedLocker{
		{name: "retention", locker: retentionCascadeLocker(&round)},
		{name: "sweep", locker: staleSweepLocker},
		{name: "scoped", locker: recoveryReplayLocker(recovery.ReplayFilter{Stage: recovery.StageReducer, ScopeIDs: []string{"rt"}})},
		{name: "stage-only", locker: recoveryReplayLocker(recovery.ReplayFilter{Stage: recovery.StageReducer})},
	})
	t.Logf("retention pruned during %d of %d rounds and deferred on a held work row in %d", racedPrunes, lockOrderRounds, deferrals)
	if racedPrunes < retentionCascadeMinRacedPrunes {
		t.Errorf("retention pruned during only %d of %d rounds, want at least %d: the cascade delete must race the other lockers",
			racedPrunes, lockOrderRounds, retentionCascadeMinRacedPrunes)
	}
}

// retentionCascadeMinRacedPrunes is the floor of stress rounds whose own
// retention pass prunes rt-g1 while the sweep and replays run. On
// PostgreSQL 18.6 the pass pruned during 78 of 150 rounds locally (72
// deferred) and 107 on the readiness runner (43 deferred); a tenth of the
// rounds keeps the race non-vacuous with margin for a slower host.
const retentionCascadeMinRacedPrunes = lockOrderRounds / 10
