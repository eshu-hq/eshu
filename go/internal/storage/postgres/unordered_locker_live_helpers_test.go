// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/recovery"

	"github.com/jackc/pgx/v5"
)

// Shared fixture for the #8261 repros: the multi-row fact_work_items lockers
// that #8205 left unordered (poison recovery, the retention cascade delete
// and projector Ack's obsolete-generation supersede) raced against the
// ordered lockers (the recovery replays and the standalone stale sweep,
// both work_item_id COLLATE "C"). Each repro seeds one small scope on top of the
// 400,000-row background of the #8205 fixture, so the planner sees
// production-shaped statistics, and drives the pair through
// raceThroughHeldRow: the outcome then depends only on the two lock orders.

// openUnorderedLockerFixture bootstraps a disposable database, with the #8205
// background rows when background is set (never the #8205 target rows). The
// held-row and stress proofs need the background, because their lock orders
// come from production-shaped plans; the EvalPlanQual proofs do not. It
// skips without a proof DSN.
func openUnorderedLockerFixture(t *testing.T, background bool) *lockOrderFixture {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #8261 unordered-locker repros")
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockOrderSeedTimeout)
	defer cancel()
	base, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	f := &lockOrderFixture{targetDSN: targetDSN, base: base, at: time.Now().UTC().Add(-time.Hour).Truncate(time.Second)}
	started := time.Now()
	if background {
		f.seedBackground(t, ctx)
	}
	var collation string
	if err := base.QueryRowContext(ctx, `SELECT datcollate FROM pg_database WHERE datname = current_database()`).Scan(&collation); err != nil {
		t.Fatalf("read database collation: %v", err)
	}
	t.Logf("seeded (background %t) in %s; database collation %s", background, time.Since(started).Round(time.Millisecond), collation)
	return f
}

// seedLockerScope inserts one scope pointing at active; the test adds the
// generation rows.
func (f *lockOrderFixture) seedLockerScope(t *testing.T, ctx context.Context, scope, active string) {
	t.Helper()
	lockOrderExec(t, ctx, f.base, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scope, f.at, active)
}

// seedLockerGeneration inserts one generation of scope. ingestedOffset orders
// generations within the scope (larger is newer).
func (f *lockOrderFixture) seedLockerGeneration(
	t *testing.T, ctx context.Context, scope, generation, status string, ingestedOffset time.Duration,
) {
	t.Helper()
	ingested := f.at.Add(ingestedOffset)
	var activated, superseded any
	switch status {
	case "active":
		activated = ingested
	case "superseded":
		superseded = f.at.Add(-30 * 24 * time.Hour)
	}
	lockOrderExec(t, ctx, f.base, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1, $2, 'snapshot', 'x', $3, $3, $4, $5, $6, '{}'::jsonb)`,
		generation, scope, ingested, status, activated, superseded)
}

// seedLockerWork inserts one work row. updatedOffset sets updated_at and
// visible_at relative to the fixture clock.
func (f *lockOrderFixture) seedLockerWork(
	t *testing.T, ctx context.Context, id, scope, generation, stage, status string, updatedOffset time.Duration,
) {
	t.Helper()
	domain := "workload_identity"
	if stage == "projector" {
		domain = "source_local"
	}
	lockOrderExec(t, ctx, f.base, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, failure_class, payload, created_at, updated_at, visible_at)
VALUES ($1, $2, $3, $4, $5, 'scope', $1, $6, 3, $7,
    jsonb_build_object('source_system', 'git'), $8, $8, $8)`,
		id, scope, generation, stage, domain, status, lockOrderClass, f.at.Add(updatedOffset))
}

// workStatuses reads the status of each id.
func (f *lockOrderFixture) workStatuses(t *testing.T, ctx context.Context, ids []string) map[string]string {
	t.Helper()
	rows, err := f.base.QueryContext(ctx, `SELECT work_item_id, status FROM fact_work_items WHERE work_item_id = ANY($1)`, ids)
	if err != nil {
		t.Fatalf("read statuses: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			t.Fatalf("scan status: %v", err)
		}
		out[id] = status
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate statuses: %v", err)
	}
	return out
}

// startLocker runs fn on its own goroutine as a lockOrderReplay.
func startLocker(ctx context.Context, db *sql.DB, fn func(context.Context, *sql.DB) ([]string, error)) lockOrderReplay {
	r := lockOrderReplay{done: make(chan lockOrderReplayResult, 1)}
	go func() {
		ids, err := fn(ctx, db)
		r.done <- lockOrderReplayResult{ids: ids, err: err}
	}()
	return r
}

// lockerVerdict names the outcome of one held-row race for the test log.
func lockerVerdict(a, b lockOrderReplayResult) string {
	switch {
	case isDeadlock(a.err) || isDeadlock(b.err):
		return "40P01"
	case a.err != nil || b.err != nil:
		return "error"
	default:
		return "one-way"
	}
}

// heldRowPair races a (started first) against b through held and fails the
// test on any error, naming a 40P01 explicitly.
func (f *lockOrderFixture) heldRowPair(
	t *testing.T, ctx context.Context, held, nameA, nameB string,
	a, b func(context.Context, *sql.DB) ([]string, error),
) (lockOrderReplayResult, lockOrderReplayResult) {
	t.Helper()
	resultA, resultB := f.raceThroughHeldRow(t, ctx, held,
		func(ctx context.Context, db *sql.DB) lockOrderReplay { return startLocker(ctx, db, a) },
		func(ctx context.Context, db *sql.DB) lockOrderReplay { return startLocker(ctx, db, b) })
	t.Logf("%s then %s through %s: %s", nameA, nameB, held, lockerVerdict(resultA, resultB))
	for name, result := range map[string]lockOrderReplayResult{nameA: resultA, nameB: resultB} {
		if result.err != nil {
			t.Errorf("%s: %v (40P01=%t)", name, result.err, isDeadlock(result.err))
		}
	}
	return resultA, resultB
}

// recoveryReplayLocker runs the production recovery replay for filter.
func recoveryReplayLocker(filter recovery.ReplayFilter) func(context.Context, *sql.DB) ([]string, error) {
	return func(ctx context.Context, db *sql.DB) ([]string, error) {
		result, err := pgrecovery.NewRecoveryStore(SQLDB{DB: db}).ReplayFailedWorkItems(ctx, filter, time.Now())
		return result.WorkItemIDs, err
	}
}

// staleSweepLocker runs one standalone stale-generation sweep pass
// (supersedeInactiveReducerGenerationsCTE). Since #10863 that statement,
// not a reducer claim, is the production locker that terminalizes stale
// rows: it locks in work_item_id COLLATE "C" order with SKIP LOCKED, so
// it never waits on the other lockers raced here.
func staleSweepLocker(ctx context.Context, db *sql.DB) ([]string, error) {
	clock := time.Now().UTC()
	_, err := newOwnGateQueue(db, &clock, "workload_identity").SupersedeStaleReducerGenerations(ctx, 1000)
	return nil, err
}

// joinIDs renders ids for a log line.
func joinIDs(ids []string) string { return strings.Join(ids, ",") }

// namedLocker is one statement of a concurrent stress round.
type namedLocker struct {
	name   string
	locker func(context.Context, *sql.DB) ([]string, error)
}

// lockerStressSleepMS is the per-row trigger sleep of the stress rounds. It
// widens the window between two row locks of one statement (a BEFORE ROW
// trigger fires with the row lock held) without changing any lock order;
// deadlock_timeout stays at its 1 s default so a cycle resolves quickly.
const lockerStressSleepMS = "2"

// lockerStressJitterMS bounds each locker's random start delay in a stress
// round, so a statement can start while another is part way through its rows
// instead of the fastest lock step always winning outright.
const lockerStressJitterMS = 160

// stressLockers runs every locker concurrently, each on its own stressSession, for
// lockOrderRounds rounds, each after a random start delay below
// lockerStressJitterMS. reset reseeds the rows before each round; check
// returns "" when a round's outcome accounts for every row. Each session
// sleeps lockerStressSleepMS per updated row in the test trigger, which the
// caller installs. It logs the 40P01 count per locker and fails the test on
// any deadlock, any other error, or any round failing the accounting.
func (f *lockOrderFixture) stressLockers(
	t *testing.T, ctx context.Context, reset func(), check func([]lockOrderReplayResult) string, lockers []namedLocker,
) {
	t.Helper()
	conns := make([]*sql.DB, len(lockers))
	for i := range lockers {
		conns[i] = f.stressSession(t)
		requireStressSessionPair(t, ctx, conns[i])
	}
	deadlocks := make([]int, len(lockers))
	accountingFailures := 0
	started := time.Now()
	for round := 0; round < lockOrderRounds; round++ {
		reset()
		results := make([]lockOrderReplayResult, len(lockers))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, l := range lockers {
			wg.Add(1)
			go func(i int, l namedLocker) {
				defer wg.Done()
				<-start
				time.Sleep(time.Duration(rand.IntN(lockerStressJitterMS)) * time.Millisecond)
				ids, err := l.locker(ctx, conns[i])
				results[i] = lockOrderReplayResult{ids: ids, err: err}
			}(i, l)
		}
		close(start)
		wg.Wait()
		for i, result := range results {
			switch {
			case isDeadlock(result.err):
				deadlocks[i]++
			case result.err != nil:
				t.Errorf("round %d %s: %v", round, lockers[i].name, result.err)
			}
		}
		if problem := check(results); problem != "" {
			accountingFailures++
			if accountingFailures <= 3 {
				t.Logf("round %d accounting: %s", round, problem)
			}
		}
	}
	parts := make([]string, len(lockers))
	total := 0
	for i, l := range lockers {
		parts[i] = fmt.Sprintf("%s=%d", l.name, deadlocks[i])
		total += deadlocks[i]
	}
	t.Logf("%d rounds in %s: 40P01 %s; rounds failing accounting=%d",
		lockOrderRounds, time.Since(started).Round(time.Millisecond), strings.Join(parts, " "), accountingFailures)
	if total != 0 {
		t.Errorf("concurrent lockers deadlocked %d times in %d rounds, want 0", total, lockOrderRounds)
	}
	if accountingFailures != 0 {
		t.Errorf("%d of %d rounds failed the row accounting", accountingFailures, lockOrderRounds)
	}
}

// lockerStressSessionConns is each stress session's connection count. A
// retention pass needs two: CountRows fills the row-count cache in its own
// short transaction on the same pool (#11937), outside the pass's outer
// transaction. On one connection that fill waits out cacheFillTimeout
// (2 s) every round, because the pass holds the only connection, and then
// skips; 150 rounds of that took about 628 s against a 900 s package clock
// (#12081). The default production pool (ESHU_POSTGRES_MAX_OPEN_CONNS, 30)
// has connections to spare, so the fill runs there.
const lockerStressSessionConns = 2

// stressSession opens one locker's handle for stressLockers: an independent
// pool of lockerStressSessionConns connections on the fixture's disposable
// database. Every connection starts with lockOrderSleepGUC set to
// lockerStressSleepMS as a startup parameter, so whichever connection a
// locker's statement draws sleeps per updated row. A session-level SET would
// reach only the connection it ran on.
func (f *lockOrderFixture) stressSession(t *testing.T) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(f.targetDSN)
	if err != nil {
		t.Fatalf("parse stress session DSN: %v", err)
	}
	cfg.RuntimeParams[lockOrderSleepGUC] = lockerStressSleepMS
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(lockerStressSessionConns)
	db.SetMaxIdleConns(lockerStressSessionConns)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// requireStressSessionPair fails the test unless db can hold two
// transactions at once and both carry the per-row trigger sleep. The second
// is the cache fill's connection; without the sleep a locker that lands on it
// would run without the widened lock window.
func requireStressSessionPair(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	pairCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	txs := make([]*sql.Tx, 0, lockerStressSessionConns)
	defer func() {
		for _, tx := range txs {
			_ = tx.Rollback()
		}
	}()
	for i := 0; i < lockerStressSessionConns; i++ {
		tx, err := db.BeginTx(pairCtx, nil)
		if err != nil {
			t.Fatalf("stress session transaction %d of %d: %v", i+1, lockerStressSessionConns, err)
		}
		txs = append(txs, tx)
		var sleep string
		if err := tx.QueryRowContext(pairCtx,
			`SELECT COALESCE(current_setting('`+lockOrderSleepGUC+`', true), '')`).Scan(&sleep); err != nil {
			t.Fatalf("read %s on stress transaction %d: %v", lockOrderSleepGUC, i+1, err)
		}
		if sleep != lockerStressSleepMS {
			t.Fatalf("stress transaction %d: %s = %q, want %q", i+1, lockOrderSleepGUC, sleep, lockerStressSleepMS)
		}
	}
}
