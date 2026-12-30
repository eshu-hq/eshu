// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11728 F2 lock order: a reopen transaction holding an uncommitted owed insert of k1 and delete of k2 against a concurrent site A insert of both keys converges with no 40P01 under INSERT-then-DELETE (the reverse order deadlocks, the seeded violation), a DO NOTHING owed insert takes no lock on a committed row, and concurrent site B batch inserts of the same keys converge; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// waitForOwedLockWait polls until a backend other than the caller waits on a
// lock, so an interleave step starts only once the other side is blocked.
func waitForOwedLockWait(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := database.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`,
		).Scan(&waiting); err != nil {
			t.Fatalf("poll lock waits: %v", err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no backend reached a lock wait within 10s")
}

// owedInterleaveWorld seeds the owed live world, owes k2 in deployment_mapping
// (committed, older), and returns k1, k2 and four connections.
func owedInterleaveWorld(t *testing.T) (context.Context, *sql.DB, [4]*sql.DB, backfill.ScopeGenerationPartition, backfill.ScopeGenerationPartition, time.Time) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 F2 interleave proofs")
	}
	ctx := context.Background()
	database, target := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	partitions := seedOwedLiveWorld(t, ctx, database, at)
	k1, k2 := partitions[0], partitions[1]
	if _, err := database.ExecContext(ctx,
		`INSERT INTO deferred_maintenance_reopen_owed (domain, scope_id, generation_id, owed_since) VALUES ('deployment_mapping', $1, $2, $3)`,
		k2.ScopeID, k2.GenerationID, at.Add(-time.Hour)); err != nil {
		t.Fatalf("seed owed k2: %v", err)
	}
	var conns [4]*sql.DB
	for i := range conns {
		conns[i] = openReducerFairnessClaimerDB(t, ctx, target)
	}
	return ctx, database, conns, k1, k2, at
}

// runReopenVersusSiteA holds a reopen transaction's owed writes for k1
// (insert) and k2 (delete) in the given order, then runs a site A insert of
// both keys through the real root seam, and returns both errors.
func runReopenVersusSiteA(t *testing.T, insertFirst bool) (database *sql.DB, k1, k2 backfill.ScopeGenerationPartition, reopenErr, siteAErr error) {
	t.Helper()
	ctx, database, conns, k1, k2, at := owedInterleaveWorld(t)
	reopen, err := conns[0].BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin reopen: %v", err)
	}
	defer func() { _ = reopen.Rollback() }()
	insertK1 := func() error {
		_, err := reopen.ExecContext(ctx, insertMaintenanceReopenOwedQuery, "deployment_mapping", []string{k1.ScopeID}, []string{k1.GenerationID}, at)
		return err
	}
	deleteK2 := func() error {
		_, err := reopen.ExecContext(ctx, deleteMaintenanceReopenOwedQuery, "deployment_mapping", []string{k2.ScopeID}, []string{k2.GenerationID})
		return err
	}
	store := NewIngestionStore(SQLDB{DB: conns[1]})
	store.Now = func() time.Time { return at.Add(time.Minute) }
	siteA := func() error {
		return store.recordMaintenanceReopenOwed(ctx, SQLDB{DB: conns[1]}, []backfill.ScopeGenerationPartition{k1, k2})
	}
	var wg sync.WaitGroup
	if insertFirst {
		if err := insertK1(); err != nil {
			t.Fatalf("reopen insert k1: %v", err)
		}
		if err := deleteK2(); err != nil {
			t.Fatalf("reopen delete k2: %v", err)
		}
		wg.Add(1)
		go func() { defer wg.Done(); siteAErr = siteA() }()
		waitForOwedLockWait(t, ctx, database)
		reopenErr = reopen.Commit()
	} else {
		if err := deleteK2(); err != nil {
			t.Fatalf("reopen delete k2: %v", err)
		}
		wg.Add(1)
		go func() { defer wg.Done(); siteAErr = siteA() }()
		waitForOwedLockWait(t, ctx, database)
		reopenErr = insertK1()
		if reopenErr == nil {
			reopenErr = reopen.Commit()
		}
	}
	if reopenErr != nil {
		_ = reopen.Rollback()
	}
	wg.Wait()
	return database, k1, k2, reopenErr, siteAErr
}

// TestMaintenanceReopenOwedInsertThenDeleteVersusSiteALive pins rule L3 on
// real Postgres. With INSERT then DELETE the reopen transaction holds k1
// (inserted) and k2 (deleted); site A inserts k1 then k2 and waits on k1. The
// reopen commits, site A finishes: no 40P01, and both keys end owed (k2 by
// site A, a newer pass's debt).
func TestMaintenanceReopenOwedInsertThenDeleteVersusSiteALive(t *testing.T) {
	database, k1, k2, reopenErr, siteAErr := runReopenVersusSiteA(t, true)
	if reopenErr != nil || siteAErr != nil {
		t.Fatalf("reopen err = %v, site A err = %v, want both nil", reopenErr, siteAErr)
	}
	for _, key := range []backfill.ScopeGenerationPartition{k1, k2} {
		var n int
		if err := database.QueryRowContext(context.Background(),
			`SELECT count(*) FROM deferred_maintenance_reopen_owed WHERE domain = 'deployment_mapping' AND scope_id = $1 AND generation_id = $2`,
			key.ScopeID, key.GenerationID).Scan(&n); err != nil || n != 1 {
			t.Fatalf("owed %v count = %d (err %v), want 1", key, n, err)
		}
	}
}

// TestMaintenanceReopenOwedDeleteThenInsertDeadlocksLive is the seeded
// violation for L3: the reverse order (DELETE k2, then INSERT k1) against the
// same site A insert forms a cycle, and Postgres aborts one side with 40P01.
func TestMaintenanceReopenOwedDeleteThenInsertDeadlocksLive(t *testing.T) {
	_, _, _, reopenErr, siteAErr := runReopenVersusSiteA(t, false)
	if !isDeadlock(reopenErr) && !isDeadlock(siteAErr) {
		t.Fatalf("reopen err = %v, site A err = %v; want a 40P01 deadlock under DELETE-then-INSERT", reopenErr, siteAErr)
	}
}

// TestMaintenanceReopenOwedDoNothingTakesNoLockOnCommittedRowLive observes
// the claim rule L3 rests on: while a site A transaction that hit a committed
// owed row (DO NOTHING) is open, another session deletes that row without
// waiting.
func TestMaintenanceReopenOwedDoNothingTakesNoLockOnCommittedRowLive(t *testing.T) {
	ctx, _, conns, k1, k2, at := owedInterleaveWorld(t)
	siteB, err := conns[0].BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = siteB.Rollback() }()
	store := NewIngestionStore(SQLDB{DB: conns[0]})
	store.Now = func() time.Time { return at }
	if err := store.recordMaintenanceReopenOwed(ctx, SQLTx{Tx: siteB}, []backfill.ScopeGenerationPartition{k1, k2}); err != nil {
		t.Fatalf("site B insert: %v", err)
	}
	other, err := conns[1].BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin other: %v", err)
	}
	defer func() { _ = other.Rollback() }()
	if _, err := other.ExecContext(ctx, `SET LOCAL lock_timeout = '500ms'`); err != nil {
		t.Fatalf("lock_timeout: %v", err)
	}
	if _, err := other.ExecContext(ctx, deleteMaintenanceReopenOwedQuery, "deployment_mapping", []string{k2.ScopeID}, []string{k2.GenerationID}); err != nil {
		t.Fatalf("delete of the committed k2 waited on the open DO NOTHING insert: %v", err)
	}
	if err := other.Commit(); err != nil {
		t.Fatalf("commit other: %v", err)
	}
	if err := siteB.Commit(); err != nil {
		t.Fatalf("commit site B: %v", err)
	}
}

// TestMaintenanceReopenOwedSiteBBatchesSameKeysConvergeLive runs four
// batch-like transactions at once for several rounds, each recording the same
// sorted partitions in both domains through the real root seam as its last
// statement. None may fail (no 40P01) and every key ends owed once.
func TestMaintenanceReopenOwedSiteBBatchesSameKeysConvergeLive(t *testing.T) {
	ctx, database, conns, _, _, at := owedInterleaveWorld(t)
	all := conns[:]
	var partitions []backfill.ScopeGenerationPartition
	rows, err := database.QueryContext(ctx, `SELECT scope_id, generation_id FROM scope_generations ORDER BY scope_id, generation_id`)
	if err != nil {
		t.Fatalf("list partitions: %v", err)
	}
	for rows.Next() {
		var p backfill.ScopeGenerationPartition
		if err := rows.Scan(&p.ScopeID, &p.GenerationID); err != nil {
			t.Fatalf("scan: %v", err)
		}
		partitions = append(partitions, p)
	}
	_ = rows.Close()
	for round := 0; round < 10; round++ {
		if _, err := database.ExecContext(ctx, `DELETE FROM deferred_maintenance_reopen_owed`); err != nil {
			t.Fatalf("reset: %v", err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(all))
		start := make(chan struct{})
		for _, conn := range all {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				tx, err := conn.BeginTx(ctx, nil)
				if err != nil {
					errs <- err
					return
				}
				store := NewIngestionStore(SQLDB{DB: conn})
				store.Now = func() time.Time { return at }
				if err := store.recordMaintenanceReopenOwed(ctx, SQLTx{Tx: tx}, partitions); err != nil {
					_ = tx.Rollback()
					errs <- err
					return
				}
				errs <- tx.Commit()
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d site B batch error = %v", round, err)
			}
		}
		var owed int
		if err := database.QueryRowContext(ctx, `SELECT count(*) FROM deferred_maintenance_reopen_owed`).Scan(&owed); err != nil {
			t.Fatalf("count: %v", err)
		}
		if owed != 2*len(partitions) {
			t.Fatalf("round %d owed = %d, want %d", round, owed, 2*len(partitions))
		}
	}
}
