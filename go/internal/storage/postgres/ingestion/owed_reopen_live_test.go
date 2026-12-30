// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11728 owed set: the bounded reopen wave over real Postgres defers its overflow into deferred_maintenance_reopen_owed, holds reopen-attributable in-flight at floor(pool/2) with zero drain, replays every owed partition on memo-hit passes within ceil(pool/budget)+1 passes, survives a generation deleted before the owed insert, and two concurrent reopen transactions over a shared owed set converge with no deadlock and no dropped replay; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// owedLivePartitions is the per-domain listed pool of the #11728 live proofs:
// at or above the wave minimum, so budget = floor(owedLivePartitions/2).
const owedLivePartitions = 25

// seedOwedLiveWorld writes owedLivePartitions scopes, one active generation
// each, and one succeeded deployment_mapping and code_import_repo_edge item
// per partition. It returns the partitions in scope order.
func seedOwedLiveWorld(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) []backfill.ScopeGenerationPartition {
	t.Helper()
	partitions := make([]backfill.ScopeGenerationPartition, 0, owedLivePartitions)
	for i := 0; i < owedLivePartitions; i++ {
		p := backfill.ScopeGenerationPartition{ScopeID: fmt.Sprintf("git:11728-%02d", i), GenerationID: fmt.Sprintf("gen-11728-%02d", i)}
		partitions = append(partitions, p)
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $3, $3, 'active', $2, '{}'::jsonb)`,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($2, $1, 'snapshot', $3, $3, 'active', $3)`,
		} {
			if _, err := db.ExecContext(ctx, stmt, p.ScopeID, p.GenerationID, at); err != nil {
				t.Fatalf("seed partition %d: %v", i, err)
			}
		}
		for _, item := range []struct{ id, domain string }{
			{fmt.Sprintf("wi-dm-%02d", i), "deployment_mapping"},
			{fmt.Sprintf("wi-ci-%02d", i), "code_import_repo_edge"},
		} {
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key, status, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', $4, $4, $1, 'succeeded', '{}'::jsonb, $5, $5)`,
				item.id, p.ScopeID, p.GenerationID, item.domain, at); err != nil {
				t.Fatalf("seed %s: %v", item.id, err)
			}
		}
	}
	return partitions
}

// owedLiveCounts reads one domain's reopen-attributable pending rows and owed
// partitions.
func owedLiveCounts(t *testing.T, ctx context.Context, db *sql.DB, domain string) (pending, owed int) {
	t.Helper()
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_items
WHERE domain = $1 AND status = 'pending' AND last_requeue_reason = 'maintenance_reopen'`, domain).Scan(&pending); err != nil {
		t.Fatalf("count pending %s: %v", domain, err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM deferred_maintenance_reopen_owed WHERE domain = $1`, domain).Scan(&owed); err != nil {
		t.Fatalf("count owed %s: %v", domain, err)
	}
	return pending, owed
}

// drainOwedLive stands in for the reducer finishing every reopened row.
func drainOwedLive(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx,
		`UPDATE fact_work_items SET status = 'succeeded', updated_at = $1 WHERE status = 'pending'`, at); err != nil {
		t.Fatalf("drain: %v", err)
	}
}

// TestMaintenanceReopenOwedMultiPassLive is the live half of the two-pass
// proof (#11728): pass 1 is an all-miss pass (empty skip-set), passes 2+ are
// memo-hit passes (every partition in the skip-set, as after pass 1's
// fan-in published its memo rows). Zero drain holds in-flight at the budget;
// with drain every owed partition replays within ceil(25/12)+1 passes.
func TestMaintenanceReopenOwedMultiPassLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 owed-set proof")
	}
	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	partitions := seedOwedLiveWorld(t, ctx, db, at)
	allHit := make(map[backfill.ScopeGenerationPartition]struct{}, len(partitions))
	for _, p := range partitions {
		allHit[p] = struct{}{}
	}
	store := NewIngestionStore(SQLDB{DB: db})
	pass := func(n int, skip map[backfill.ScopeGenerationPartition]struct{}) {
		store.Now = func() time.Time { return at.Add(time.Duration(n) * time.Minute) }
		if err := store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, skip); err != nil {
			t.Fatalf("pass %d: %v", n, err)
		}
	}

	pass(1, map[backfill.ScopeGenerationPartition]struct{}{})
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if pending, owed := owedLiveCounts(t, ctx, db, domain); pending != 12 || owed != 13 {
			t.Fatalf("pass 1 %s pending=%d owed=%d, want 12 and 13", domain, pending, owed)
		}
	}
	// Zero drain: 13 listed + 12 in flight = 25, budget 12 - 12 = 0.
	pass(2, allHit)
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if pending, owed := owedLiveCounts(t, ctx, db, domain); pending != 12 || owed != 13 {
			t.Fatalf("zero-drain pass %s pending=%d owed=%d, want 12 and 13 (in flight must not grow)", domain, pending, owed)
		}
	}
	for n := 3; n <= 5; n++ {
		drainOwedLive(t, ctx, db, at.Add(time.Duration(n)*time.Minute))
		pass(n, allHit)
	}
	for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
		if _, owed := owedLiveCounts(t, ctx, db, domain); owed != 0 {
			t.Fatalf("%s owed after drained memo-hit passes = %d, want 0", domain, owed)
		}
	}
	var neverReopened int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_work_items WHERE domain IN ('deployment_mapping', 'code_import_repo_edge') AND reopened_at IS NULL`,
	).Scan(&neverReopened); err != nil {
		t.Fatalf("count never reopened: %v", err)
	}
	if neverReopened != 0 {
		t.Fatalf("%d items never reopened: a deferred replay was dropped", neverReopened)
	}
}

// TestMaintenanceReopenOwedInsertSkipsDeletedGenerationLive deletes a
// generation between the wave's plan and its owed insert: the insert must
// skip it instead of failing the foreign key and rolling back the pass.
func TestMaintenanceReopenOwedInsertSkipsDeletedGenerationLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 owed-set proof")
	}
	ctx := context.Background()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	partitions := seedOwedLiveWorld(t, ctx, db, at)[:3]
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = $1`, partitions[1].GenerationID); err != nil {
		t.Fatalf("retention delete: %v", err)
	}
	scopes, generations := partitionColumns(partitions)
	result, err := tx.ExecContext(ctx, insertMaintenanceReopenOwedQuery, "deployment_mapping", scopes, generations, at)
	if err != nil {
		t.Fatalf("owed insert with a deleted generation error = %v, want nil", err)
	}
	if n, _ := result.RowsAffected(); n != 2 {
		t.Fatalf("owed insert rows = %d, want 2 (the deleted generation skipped)", n)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// TestMaintenanceReopenOwedConcurrentPassesConvergeLive runs four reopen
// transactions at once, each on its own connection, over a shared owed set,
// for several rounds. No pass may fail (a 40P01 deadlock would), reopen
// in flight stays within the budget, and every listed item ends either
// reopened or owed: no wanted replay is dropped.
func TestMaintenanceReopenOwedConcurrentPassesConvergeLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11728 owed-set proof")
	}
	ctx := context.Background()
	db, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
	at := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	partitions := seedOwedLiveWorld(t, ctx, db, at)
	conns := make([]*sql.DB, 4)
	for i := range conns {
		conns[i] = openReducerFairnessClaimerDB(t, ctx, targetDSN)
	}
	const rounds = 20
	for round := 0; round < rounds; round++ {
		roundAt := at.Add(time.Duration(round) * time.Hour)
		drainOwedLive(t, ctx, db, roundAt)
		if _, err := db.ExecContext(ctx, `DELETE FROM deferred_maintenance_reopen_owed`); err != nil {
			t.Fatalf("round %d reset owed: %v", round, err)
		}
		// Owe every third partition (older debt) for both domains.
		for i := 0; i < len(partitions); i += 3 {
			for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
				if _, err := db.ExecContext(ctx, `
INSERT INTO deferred_maintenance_reopen_owed (domain, scope_id, generation_id, owed_since) VALUES ($1, $2, $3, $4)`,
					domain, partitions[i].ScopeID, partitions[i].GenerationID, roundAt.Add(-time.Hour)); err != nil {
					t.Fatalf("round %d seed owed: %v", round, err)
				}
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
				// Alternate all-miss and all-hit skip-sets across passes.
				skip := map[backfill.ScopeGenerationPartition]struct{}{}
				if k%2 == 1 {
					for _, p := range partitions {
						skip[p] = struct{}{}
					}
				}
				errs <- store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, skip)
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d concurrent reopen pass error = %v", round, err)
			}
		}
		for _, domain := range []string{"deployment_mapping", "code_import_repo_edge"} {
			pending, _ := owedLiveCounts(t, ctx, db, domain)
			if pending > owedLivePartitions/2 {
				t.Fatalf("round %d %s reopen in flight = %d, want <= %d", round, domain, pending, owedLivePartitions/2)
			}
			var dropped int
			if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_items AS work
WHERE work.domain = $1 AND work.status = 'succeeded'
  AND NOT EXISTS (
      SELECT 1 FROM deferred_maintenance_reopen_owed AS owed
      WHERE owed.domain = work.domain AND owed.scope_id = work.scope_id AND owed.generation_id = work.generation_id)`,
				domain).Scan(&dropped); err != nil {
				t.Fatalf("round %d count dropped: %v", round, err)
			}
			if dropped != 0 {
				t.Fatalf("round %d %s: %d succeeded items neither reopened nor owed after an all-miss pass", round, domain, dropped)
			}
		}
	}
}
