// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11728 family 1b targeted-versus-whole interleave: on real Postgres a whole maintenance pass and three partition-scoped passes run at once over the same changed partitions for ten rounds, each writing site A and site B owed rows and deleting the ones its reopen replays; no pass fails (no 40P01), every changed partition's items end each round reopened or owed (no lost replay), and drained whole passes empty the owed table; every round stamps updated_at in reverse work item id order, and deterministic two-row proofs have a blocker lock item a, wait until the targeted relationship reopen or the whole/targeted correlation reopen blocks behind it, then lock item b, which deadlocks (40P01) if any reopen updates in listing order instead of id order (rule L1); disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// targetedInterleaveChanged is the number of partitions each round changes
// (memo rows deleted, as after a new generation), below the wave budget of
// floor(25/2) so the whole pass admits every miss in the round.
const targetedInterleaveChanged = 9

// targetedInterleaveOwed is the targeted passes' owed partitions: three
// passes over overlapping thirds of the changed partitions.
func targetedInterleaveOwed() [][]OwedPartition {
	part := func(i int) OwedPartition {
		return OwedPartition{ScopeID: fmt.Sprintf("git:f2-%02d", i), GenerationID: fmt.Sprintf("gen-f2-%02d", i)}
	}
	return [][]OwedPartition{
		{part(0), part(1), part(2), part(3)},
		{part(3), part(4), part(5), part(6)},
		{part(6), part(7), part(8), part(0)},
	}
}

// stampReverseIDOrderLive gives every succeeded f2 work item a distinct
// updated_at in reverse work item id order (partition i at at minus i
// seconds), so every reopen listing (ORDER BY updated_at, work_item_id)
// returns the relationship items in the reverse of the id order the whole
// pass's wave updates them in. drainOwedLive alone stamps one updated_at on
// every row, where listing order and id order agree and a reopen that
// updates in listing order can never cross the whole pass.
func stampReverseIDOrderLive(t *testing.T, ctx context.Context, database *sql.DB, at time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET updated_at = $1::timestamptz - substring(scope_id from 'git:f2-([0-9]+)')::int * interval '1 second'
WHERE scope_id LIKE 'git:f2-%' AND status = 'succeeded'`, at); err != nil {
		t.Fatalf("stamp reverse id order: %v", err)
	}
}

// settleTargetedInterleave runs drained whole passes until the owed table is
// empty, failing after maxPasses.
func settleTargetedInterleave(t *testing.T, ctx context.Context, database *sql.DB, store IngestionStore, at time.Time, maxPasses int) {
	t.Helper()
	for n := 0; n < maxPasses; n++ {
		passAt := at.Add(time.Duration(n) * time.Minute)
		drainOwedLive(t, ctx, database, passAt)
		store.Now = func() time.Time { return passAt }
		if err := store.RunDeferredRelationshipMaintenance(ctx, nil, nil); err != nil {
			t.Fatalf("settling whole pass %d: %v", n, err)
		}
		if f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`) == 0 {
			return
		}
	}
	t.Fatalf("owed rows after %d drained whole passes = %d, want 0", maxPasses,
		f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`))
}

// TestMaintenanceReopenOwedTargetedVersusWholeInterleaveLive runs, each
// round, one whole maintenance pass and three partition-scoped passes at
// once on their own connections over the same changed partitions. Every
// pass writes owed rows (site B in its batches, site A before its memo
// publish) and its reopen deletes the rows it replayed, so the owed writers
// and deleters of both pass kinds interleave on the same keys. No pass may
// fail (a 40P01 deadlock would), and every item of a changed partition must
// end the round reopened or owed. After the rounds, drained whole passes
// must empty the owed table.
func TestMaintenanceReopenOwedTargetedVersusWholeInterleaveLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 targeted interleave proof")
	}
	ctx := context.Background()
	database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	seedF2LiveCorpus(t, ctx, database, at)
	// The targeted catalog guard needs a memo baseline: settle the corpus
	// with whole passes first.
	settleTargetedInterleave(t, ctx, database, NewIngestionStore(SQLDB{DB: database}), at, 6)

	conns := make([]*sql.DB, 4)
	for i := range conns {
		conns[i] = openReducerFairnessClaimerDB(t, ctx, targetDSN)
	}
	owedSets := targetedInterleaveOwed()
	const rounds = 10
	for round := 0; round < rounds; round++ {
		roundAt := at.Add(time.Duration(round+1) * time.Hour)
		drainOwedLive(t, ctx, database, roundAt)
		stampReverseIDOrderLive(t, ctx, database, roundAt)
		for _, stmt := range []string{
			`UPDATE fact_work_items SET reopened_at = NULL WHERE scope_id LIKE 'git:f2-%'`,
			fmt.Sprintf(`DELETE FROM deferred_backfill_partition_memo WHERE scope_id IN (SELECT format('git:f2-%%s', lpad(i::text, 2, '0')) FROM generate_series(0, %d) AS i)`,
				targetedInterleaveChanged-1),
		} {
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("round %d reset: %v", round, err)
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(conns))
		start := make(chan struct{})
		for k, conn := range conns {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				store := NewIngestionStore(SQLDB{DB: conn})
				store.Now = func() time.Time { return roundAt.Add(time.Duration(k) * time.Second) }
				if k == 0 {
					errs <- store.RunDeferredRelationshipMaintenance(ctx, nil, nil)
					return
				}
				_, err := store.RunDeferredRelationshipMaintenanceForPartitions(ctx, nil, nil, owedSets[k-1])
				errs <- err
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if isDeadlock(err) {
				t.Fatalf("round %d: 40P01 between the targeted and whole passes: %v", round, err)
			}
			if err != nil {
				t.Fatalf("round %d concurrent pass error = %v", round, err)
			}
		}
		dropped := f2LiveCount(t, ctx, database, fmt.Sprintf(`
SELECT count(*) FROM fact_work_items AS work
WHERE work.scope_id IN (SELECT format('git:f2-%%s', lpad(i::text, 2, '0')) FROM generate_series(0, %d) AS i)
  AND work.domain IN ('deployment_mapping', 'code_import_repo_edge')
  AND work.reopened_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM deferred_maintenance_reopen_owed AS owed
      WHERE owed.domain = work.domain AND owed.scope_id = work.scope_id AND owed.generation_id = work.generation_id)`,
			targetedInterleaveChanged-1))
		if dropped != 0 {
			t.Fatalf("round %d: %d items of changed partitions neither reopened nor owed: a replay was lost", round, dropped)
		}
	}
	settleTargetedInterleave(t, ctx, database, NewIngestionStore(SQLDB{DB: database}), at.Add(time.Duration(rounds+1)*time.Hour), 6)
}

// TestTargetedReopenLocksInWholeWaveOrderLive is the deterministic half of
// the lock-order proof (#11728 family 1b, rule L1). Two shared
// deployment_mapping items a < b by work item id are stamped so b has the
// older updated_at: the targeted listing returns b before a. A blocker
// transaction plays the whole pass's wave, which updates in id order with
// the production per-id reopen statement: it locks a, waits until the
// targeted reopen is blocked behind it, then updates b and commits.
//
// With the targeted reopen in id order (the fix), it waits on a and holds
// nothing the blocker needs, so the blocker updates b, commits, and the
// targeted transaction finishes. With the old listing order, the targeted
// reopen locks b first and then waits on a, while the blocker waits on b:
// a two-row cycle that the deadlock detector breaks with 40P01 after
// deadlock_timeout, failing this test.
func TestTargetedReopenLocksInWholeWaveOrderLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 targeted lock-order proof")
	}
	ctx := context.Background()
	database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	seedF2LiveCorpus(t, ctx, database, at)
	stampReverseIDOrderLive(t, ctx, database, at)
	const itemA, itemB = "gen-f2-00/deployment_mapping", "gen-f2-01/deployment_mapping"
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "git:f2-00", GenerationID: "gen-f2-00"},
		{ScopeID: "git:f2-01", GenerationID: "gen-f2-01"},
	}
	reopenSQL := reducerqueue.ReopenSucceededReducerWork(telemetry.RequeueReasonMaintenanceReopen)

	blockerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	blocker, err := blockerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin blocker: %v", err)
	}
	defer func() { _ = blocker.Rollback() }()
	var blockerPID int
	if err := blocker.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatalf("blocker pid: %v", err)
	}
	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemA); err != nil {
		t.Fatalf("blocker reopen %s: %v", itemA, err)
	}

	targetedStore := NewIngestionStore(SQLDB{DB: openReducerFairnessClaimerDB(t, ctx, targetDSN)})
	targetedDone := make(chan error, 1)
	go func() {
		store := targetedStore
		store.Now = func() time.Time { return at }
		_, err := store.TargetedStore().ReopenTargetedMaintenanceWorkItems(
			ctx, nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
		targetedDone <- err
	}()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := database.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("poll blocked backends: %v", err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-targetedDone:
			t.Fatalf("targeted reopen finished (err=%v) without waiting on the blocker's lock on %s", err, itemA)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("targeted reopen never blocked behind the whole-wave blocker")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemB); err != nil {
		if isDeadlock(err) {
			t.Fatalf("whole-wave blocker hit 40P01 on %s: the targeted reopen took the locks out of id order: %v", itemB, err)
		}
		t.Fatalf("blocker reopen %s: %v", itemB, err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatalf("commit blocker: %v", err)
	}
	if err := <-targetedDone; err != nil {
		if isDeadlock(err) {
			t.Fatalf("targeted reopen hit 40P01: it took the locks out of the whole wave's id order: %v", err)
		}
		t.Fatalf("targeted reopen: %v", err)
	}
}

// runLockOrderBlockerLive runs the deterministic two-row rule L1 proof on real
// Postgres: a blocker transaction locks itemA with the production reopen
// UPDATE, starts runContender on a separate connection, waits until Postgres
// reports the contender blocked behind the blocker, then updates itemB and
// commits. A contender that updates in ascending id order waits on itemA while
// holding no lock on itemB, so both commit; a contender that updates in
// reverse-id listing order locks itemB first and triggers 40P01.
func runLockOrderBlockerLive(
	t *testing.T,
	ctx context.Context,
	observer *sql.DB,
	targetDSN string,
	at time.Time,
	itemA, itemB, label string,
	runContender func(*sql.DB) error,
) {
	t.Helper()
	reopenSQL := reducerqueue.ReopenSucceededReducerWork(telemetry.RequeueReasonMaintenanceReopen)
	blockerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	blocker, err := blockerDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin blocker: %v", err)
	}
	defer func() { _ = blocker.Rollback() }()
	var blockerPID int
	if err := blocker.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatalf("blocker pid: %v", err)
	}
	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemA); err != nil {
		t.Fatalf("blocker reopen %s: %v", itemA, err)
	}

	contenderDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	contenderDone := make(chan error, 1)
	go func() {
		contenderDone <- runContender(contenderDB)
	}()

	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := observer.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("poll blocked backends: %v", err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-contenderDone:
			t.Fatalf("%s finished (err=%v) without waiting on the blocker's lock on %s", label, err, itemA)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never blocked behind the blocker on %s", label, itemA)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := blocker.ExecContext(ctx, reopenSQL, at, itemB); err != nil {
		if isDeadlock(err) {
			t.Fatalf("blocker hit 40P01 on %s: %s took locks out of id order: %v", itemB, label, err)
		}
		t.Fatalf("blocker reopen %s: %v", itemB, err)
	}
	if err := blocker.Commit(); err != nil {
		t.Fatalf("commit blocker: %v", err)
	}
	if err := <-contenderDone; err != nil {
		if isDeadlock(err) {
			t.Fatalf("%s hit 40P01: it took locks out of id order: %v", label, err)
		}
		t.Fatalf("%s: %v", label, err)
	}
}

// TestReopenCorrelationLocksInWorkItemIDOrderLive is the deterministic rule L1
// proof for correlation domains (#11728) on both the targeted pass
// (ReopenTargetedMaintenanceWorkItems) and the whole pass
// (reopenCorrelationDomain via ReopenSucceededReducerWorkItems). Two succeeded
// kubernetes_correlation_materialization items a < b by work_item_id are
// stamped with reverse updated_at order so Postgres listings return b before a.
// A blocker locks a, waits for the reopen transaction to block behind it, then
// locks b and commits. Without L1 sorting, the reopen locks b first and waits
// on a while the blocker waits on b, producing a deterministic 40P01 deadlock.
func TestReopenCorrelationLocksInWorkItemIDOrderLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 correlation lock-order proof")
	}
	const (
		domain = "kubernetes_correlation_materialization"
		itemA  = "gen-f2-00/kubernetes_correlation_materialization"
		itemB  = "gen-f2-01/kubernetes_correlation_materialization"
	)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "git:f2-00", GenerationID: "gen-f2-00"},
		{ScopeID: "git:f2-01", GenerationID: "gen-f2-01"},
	}
	seedCorrelation := func(t *testing.T, ctx context.Context, database *sql.DB) {
		t.Helper()
		seedF2LiveCorpus(t, ctx, database, at)
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
VALUES
  ($1, 'git:f2-00', 'gen-f2-00', 'reducer', $3, 'succeeded', 1, '{}'::jsonb, $4, $4),
  ($2, 'git:f2-01', 'gen-f2-01', 'reducer', $3, 'succeeded', 1, '{}'::jsonb, $4, $4)`,
			itemA, itemB, domain, at); err != nil {
			t.Fatalf("seed correlation work items: %v", err)
		}
		stampReverseIDOrderLive(t, ctx, database, at)
	}

	t.Run("targeted", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
		seedCorrelation(t, ctx, database)
		skipped := map[backfill.ScopeGenerationPartition]struct{}{
			affected[0]: {},
			affected[1]: {},
		}
		runLockOrderBlockerLive(t, ctx, database, targetDSN, at, itemA, itemB, "targeted correlation reopen", func(conn *sql.DB) error {
			store := NewIngestionStore(SQLDB{DB: conn})
			store.Now = func() time.Time { return at }
			_, err := store.TargetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil, affected, skipped)
			return err
		})
	})

	t.Run("whole", func(t *testing.T) {
		ctx := context.Background()
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
		seedCorrelation(t, ctx, database)
		runLockOrderBlockerLive(t, ctx, database, targetDSN, at, itemA, itemB, "whole correlation reopen", func(conn *sql.DB) error {
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			store := IngestionStore{database: SQLTx{Tx: tx}, Now: func() time.Time { return at }}
			if _, err := store.ReopenSucceededReducerWorkItems(ctx, nil, nil, []string{domain}); err != nil {
				return err
			}
			return tx.Commit()
		})
	})
}
