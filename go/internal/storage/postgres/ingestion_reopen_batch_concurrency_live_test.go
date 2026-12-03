// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11942 Stage 2A ordered set-based ReopenSucceededBatch live PostgreSQL 18 proof: proves byte-for-byte row/domain parity against single-row ReopenSucceeded (including container_image_identity v2/v3 authorization statuses and non-succeeded/projector exclusion), Read Committed EvalPlanQual predicate recheck (concurrently transitioned row is dropped while untouched sibling transitions), deterministic Lock-Order Rule L1 ascending COLLATE C lock acquisition (0 40P01 deadlocks under reverse input order and overlapping whole+targeted passes under -race), bootstrap-index nil-skip-set multi-chunk (>500) full-reopen parity, and EXPLAIN (ANALYZE, BUFFERS) LockRows-over-COLLATE-C-Sort under both force_custom_plan and force_generic_plan; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type reopenRowSnapshot struct {
	Status         string
	AttemptCount   int
	V2Auth         string
	V3Auth         string
	LeaseOwner     sql.NullString
	ClaimUntil     sql.NullTime
	VisibleAt      sql.NullTime
	NextAttemptAt  sql.NullTime
	UpdatedAt      time.Time
	ReopenedAt     sql.NullTime
	RequeueReason  sql.NullString
	FailureClass   sql.NullString
	FailureMessage sql.NullString
	FailureDetails sql.NullString
}

func snapshotWorkItemRow(t *testing.T, ctx context.Context, db *sql.DB, id string) reopenRowSnapshot {
	t.Helper()
	var s reopenRowSnapshot
	err := db.QueryRowContext(ctx, `
SELECT status, attempt_count,
       container_image_identity_v2_authorized_status,
       container_image_identity_v3_authorized_status,
       lease_owner, claim_until, visible_at, next_attempt_at,
       updated_at, reopened_at, last_requeue_reason,
       failure_class, failure_message, failure_details::text
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(
		&s.Status, &s.AttemptCount, &s.V2Auth, &s.V3Auth,
		&s.LeaseOwner, &s.ClaimUntil, &s.VisibleAt, &s.NextAttemptAt,
		&s.UpdatedAt, &s.ReopenedAt, &s.RequeueReason,
		&s.FailureClass, &s.FailureMessage, &s.FailureDetails,
	)
	if err != nil {
		t.Fatalf("snapshot %s: %v", id, err)
	}
	return s
}

func TestReopenSucceededBatchLiveProof(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #11942 Stage 2A batch reopen live proof")
	}
	ctx := context.Background()
	at := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)

	t.Run("row_and_domain_parity_with_single_row_reopen", func(t *testing.T) {
		database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		seed := func(prefix string) {
			if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
				"scope-"+prefix, at, "gen-"+prefix); err != nil {
				t.Fatalf("seed scope %s: %v", prefix, err)
			}
			if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'poll', $3, $3, 'active', $3)`,
				"gen-"+prefix, "scope-"+prefix, at); err != nil {
				t.Fatalf("seed gen %s: %v", prefix, err)
			}
			rows := []struct {
				suffix, stage, domain, status string
				v2, v3                        bool
			}{
				{"dm", "reducer", "deployment_mapping", "succeeded", false, false},
				{"ci", "reducer", "code_import_repo_edge", "succeeded", false, false},
				{"id", "reducer", "container_image_identity", "succeeded", true, true},
				{"pend", "reducer", "deployment_mapping", "pending", false, false},
				{"dead", "reducer", "deployment_mapping", "dead_letter", false, false},
				{"proj", "projector", "source_local", "succeeded", false, false},
			}
			for _, r := range rows {
				if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    container_image_identity_v2_required, container_image_identity_v2_authorized_status,
    container_image_identity_v3_required, container_image_identity_v3_authorized_status,
    lease_owner, claim_until, failure_class, failure_message, failure_details,
    payload, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, 3, $7, CASE WHEN $7 THEN 'succeeded' ELSE '' END, $8, CASE WHEN $8 THEN 'succeeded' ELSE '' END,
          'old-owner', $9, 'transient', 'old msg', '{"k":"v"}'::jsonb, '{}'::jsonb, $9, $9)`,
					prefix+"-"+r.suffix, "scope-"+prefix, "gen-"+prefix, r.stage, r.domain, r.status,
					r.v2, r.v3, at.Add(-time.Hour)); err != nil {
					t.Fatalf("seed item %s-%s: %v", prefix, r.suffix, err)
				}
			}
		}
		seed("single")
		seed("batch")

		reopenAt := at.Add(time.Minute)
		queue := ReducerQueue{database: SQLDB{DB: database}, Now: func() time.Time { return reopenAt }}
		suffixes := []string{"dm", "ci", "id", "pend", "dead", "proj"}
		var singleTransitioned int64
		for _, s := range suffixes {
			ok, err := queue.ReopenSucceeded(ctx, "single-"+s, telemetry.RequeueReasonMaintenanceReopen)
			if err != nil {
				t.Fatalf("ReopenSucceeded(single-%s): %v", s, err)
			}
			if ok {
				singleTransitioned++
			}
		}
		// Pass reversed + duplicated IDs to ReopenSucceededBatch to verify sort + dedup + parity.
		batchIDs := []string{"batch-proj", "batch-dead", "batch-pend", "batch-id", "batch-ci", "batch-dm", "batch-dm"}
		batchTransitioned, err := queue.ReopenSucceededBatch(ctx, batchIDs, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("ReopenSucceededBatch: %v", err)
		}
		if singleTransitioned != 3 || batchTransitioned != 3 {
			t.Fatalf("transitioned single=%d batch=%d, want 3/3", singleTransitioned, batchTransitioned)
		}
		for _, s := range suffixes {
			gotSingle := snapshotWorkItemRow(t, ctx, database, "single-"+s)
			gotBatch := snapshotWorkItemRow(t, ctx, database, "batch-"+s)
			if !reflect.DeepEqual(gotSingle, gotBatch) {
				t.Fatalf("row parity mismatch for %s:\nsingle=%+v\nbatch =%+v", s, gotSingle, gotBatch)
			}
		}
	})

	t.Run("evalplanqual_recheck_and_l1_lock_order_under_read_committed", func(t *testing.T) {
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
		seedF2LiveCorpus(t, ctx, database, at)
		const itemA, itemB = "gen-f2-00/deployment_mapping", "gen-f2-01/deployment_mapping"
		tx1At, tx2At := at.Add(time.Minute), at.Add(2*time.Minute)

		// Case A: Tx1 updates itemA uncommitted; Tx2 runs ReopenSucceededBatch([itemB, itemA]).
		// Under L1, Tx2 blocks on itemA (holding no lock on itemB). When Tx1 commits,
		// EvalPlanQual drops itemA (status='pending') and Tx2 reopens ONLY itemB (transitioned=1).
		tx1DB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		tx1, err := tx1DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx1: %v", err)
		}
		defer func() { _ = tx1.Rollback() }()
		var tx1PID int
		if err := tx1.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&tx1PID); err != nil {
			t.Fatalf("tx1 pid: %v", err)
		}
		if _, err := tx1.ExecContext(ctx, reopenSucceededReducerWork(telemetry.RequeueReasonMaintenanceReopen), tx1At, itemA); err != nil {
			t.Fatalf("tx1 reopen %s: %v", itemA, err)
		}

		tx2DB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		type batchRes struct {
			n   int64
			err error
		}
		tx2Done := make(chan batchRes, 1)
		go func() {
			q := ReducerQueue{database: SQLDB{DB: tx2DB}, Now: func() time.Time { return tx2At }}
			n, runErr := q.ReopenSucceededBatch(ctx, []string{itemB, itemA}, telemetry.RequeueReasonMaintenanceReopen)
			tx2Done <- batchRes{n: n, err: runErr}
		}()

		waitForBlockedBackend(t, ctx, database, tx1PID)
		if err := tx1.Commit(); err != nil {
			t.Fatalf("commit tx1: %v", err)
		}
		res := <-tx2Done
		if res.err != nil {
			t.Fatalf("tx2 ReopenSucceededBatch error = %v", res.err)
		}
		if res.n != 1 {
			t.Fatalf("EvalPlanQual recheck: tx2 transitioned = %d, want 1 (itemA dropped, itemB reopened)", res.n)
		}
		snapA := snapshotWorkItemRow(t, ctx, database, itemA)
		snapB := snapshotWorkItemRow(t, ctx, database, itemB)
		if !snapA.ReopenedAt.Valid || !snapA.ReopenedAt.Time.Equal(tx1At) {
			t.Fatalf("itemA reopened_at = %v, want tx1's %v (EPQ must not overwrite)", snapA.ReopenedAt, tx1At)
		}
		if !snapB.ReopenedAt.Valid || !snapB.ReopenedAt.Time.Equal(tx2At) {
			t.Fatalf("itemB reopened_at = %v, want tx2's %v", snapB.ReopenedAt, tx2At)
		}

		// Case B: Tx1 locks itemC, waits for Tx2's reverse-ordered batch [itemD, itemC] to block on itemC,
		// then Tx1 also locks and updates itemD and commits. Proves L1 ascending lock order (0 40P01) + EPQ drops both (n=0).
		const itemC, itemD = "gen-f2-02/deployment_mapping", "gen-f2-03/deployment_mapping"
		runLockOrderBlockerLive(t, ctx, database, targetDSN, tx1At, itemC, itemD, "ReopenSucceededBatch reverse input", func(conn *sql.DB) error {
			q := ReducerQueue{database: SQLDB{DB: conn}, Now: func() time.Time { return tx2At }}
			n, runErr := q.ReopenSucceededBatch(ctx, []string{itemD, itemC}, telemetry.RequeueReasonMaintenanceReopen)
			if runErr != nil {
				return runErr
			}
			if n != 0 {
				return fmt.Errorf("expected EPQ to drop both committed rows (n=0), got n=%d", n)
			}
			return nil
		})
	})

	t.Run("concurrent_whole_and_targeted_overlap_zero_deadlocks", func(t *testing.T) {
		database, targetDSN := openReducerFairnessDBWithSchema(t, ctx, dsn)
		seedF2LiveCorpus(t, ctx, database, at)
		conns := make([]*sql.DB, 4)
		for i := range conns {
			conns[i] = openReducerFairnessClaimerDB(t, ctx, targetDSN)
		}
		allAffected := make([]backfill.ScopeGenerationPartition, 0, f2LivePartitions)
		for i := 0; i < f2LivePartitions; i++ {
			allAffected = append(allAffected, backfill.ScopeGenerationPartition{
				ScopeID: fmt.Sprintf("git:f2-%02d", i), GenerationID: fmt.Sprintf("gen-f2-%02d", i),
			})
		}
		for round := 0; round < 5; round++ {
			roundAt := at.Add(time.Duration(round+1) * time.Hour)
			drainOwedLive(t, ctx, database, roundAt)
			stampReverseIDOrderLive(t, ctx, database, roundAt)
			if _, err := database.ExecContext(ctx, `DELETE FROM deferred_maintenance_reopen_owed`); err != nil {
				t.Fatalf("clear owed: %v", err)
			}
			var wg sync.WaitGroup
			var totalTransitioned atomic.Int64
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
						errs <- store.reopenMaintenanceWorkItemsInTransaction(ctx, nil, nil, map[backfill.ScopeGenerationPartition]struct{}{})
						return
					}
					subset := allAffected[(k-1)*6 : min((k-1)*6+12, len(allAffected))]
					_, runErr := store.targetedStore().ReopenTargetedMaintenanceWorkItems(ctx, nil, nil, subset, map[backfill.ScopeGenerationPartition]struct{}{})
					errs <- runErr
				}()
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if isDeadlock(err) {
					t.Fatalf("round %d hit 40P01 deadlock: %v", round, err)
				}
				if err != nil {
					t.Fatalf("round %d concurrent reopen error: %v", round, err)
				}
			}
			_ = totalTransitioned.Load()
			pending := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'git:f2-%' AND status = 'pending'`)
			if pending == 0 {
				t.Fatalf("round %d reopened 0 items", round)
			}
		}
	})

	t.Run("bootstrap_nil_skipset_multi_chunk_full_reopen_and_explain", func(t *testing.T) {
		database, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		const totalItems = 600 // spans 2 ordered chunks (500 + 100)
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT format('git:boot-%s', lpad(i::text, 4, '0')), 'repository', 'git', format('git:boot-%s', lpad(i::text, 4, '0')), 'git', format('git:boot-%s', lpad(i::text, 4, '0')), $1, $1, 'active', format('gen-boot-%s', lpad(i::text, 4, '0')), '{}'::jsonb
FROM generate_series(1, $2) AS i`,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT format('gen-boot-%s', lpad(i::text, 4, '0')), format('git:boot-%s', lpad(i::text, 4, '0')), 'poll', $1, $1, 'active', $1
FROM generate_series(1, $2) AS i`,
			`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, payload, created_at, updated_at)
SELECT format('wi-boot-%s', lpad(i::text, 4, '0')), format('git:boot-%s', lpad(i::text, 4, '0')), format('gen-boot-%s', lpad(i::text, 4, '0')), 'reducer', 'deployment_mapping', 'succeeded', 1, '{}'::jsonb, $1::timestamptz, $1::timestamptz - (i * interval '1 second')
FROM generate_series(1, $2) AS i`,
		} {
			if _, err := database.ExecContext(ctx, stmt, at, totalItems); err != nil {
				t.Fatalf("seed bootstrap 600 items: %v", err)
			}
		}
		_, _ = database.ExecContext(ctx, `ANALYZE fact_work_items`)

		// Measure BEFORE (500 single-row ReopenSucceeded in a rolled-back tx) vs AFTER (1 ordered batch of 500 in a rolled-back tx) + EXPLAIN (ANALYZE, BUFFERS).
		ids500 := make([]string, 500)
		for i := range ids500 {
			ids500[i] = fmt.Sprintf("wi-boot-%04d", 500-i)
		}
		singleStart := time.Now()
		txSingle, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin single bench tx: %v", err)
		}
		singleQ := ReducerQueue{database: SQLTx{Tx: txSingle}, Now: func() time.Time { return at.Add(time.Minute) }}
		for _, id := range ids500 {
			if _, err := singleQ.ReopenSucceeded(ctx, id, telemetry.RequeueReasonMaintenanceReopen); err != nil {
				_ = txSingle.Rollback()
				t.Fatalf("single bench reopen: %v", err)
			}
		}
		singleElapsed := time.Since(singleStart)
		_ = txSingle.Rollback()

		batchStart := time.Now()
		txBatch, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin batch bench tx: %v", err)
		}
		batchQ := ReducerQueue{database: SQLTx{Tx: txBatch}, Now: func() time.Time { return at.Add(time.Minute) }}
		nBatch, err := batchQ.ReopenSucceededBatch(ctx, ids500, telemetry.RequeueReasonMaintenanceReopen)
		batchElapsed := time.Since(batchStart)
		_ = txBatch.Rollback()
		if err != nil || nBatch != 500 {
			t.Fatalf("batch bench = (%d, %v), want (500, nil)", nBatch, err)
		}
		t.Logf("Reopen 500 rows: BEFORE single-row loop = %s, AFTER ordered set-based batch = %s", singleElapsed, batchElapsed)

		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("conn for EXPLAIN: %v", err)
		}
		defer func() { _ = conn.Close() }()
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			explainTx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin explain tx (%s): %v", mode, err)
			}
			_, _ = explainTx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode)
			rows, err := explainTx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+reopenSucceededReducerWorkBatch(telemetry.RequeueReasonMaintenanceReopen), at.Add(time.Minute), array.StringArray(ids500))
			if err != nil {
				_ = explainTx.Rollback()
				t.Fatalf("EXPLAIN (%s): %v", mode, err)
			}
			var lines []string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					_ = rows.Close()
					_ = explainTx.Rollback()
					t.Fatalf("scan explain: %v", err)
				}
				lines = append(lines, line)
			}
			_ = rows.Close()
			_ = explainTx.Rollback()
			plan := strings.Join(lines, "\n")
			t.Logf("AFTER reopenSucceededReducerWorkBatch EXPLAIN (ANALYZE, BUFFERS) [%s]:\n%s", mode, plan)
			if !strings.Contains(plan, "LockRows") || !strings.Contains(plan, `COLLATE "C"`) {
				t.Fatalf("batch reopen plan (%s) missing LockRows / COLLATE \"C\" ordering:\n%s", mode, plan)
			}
		}

		// Execute real bootstrap-index nil-skip-set full reopen over all 600 items.
		store := NewIngestionStore(SQLDB{DB: database})
		store.Now = func() time.Time { return at.Add(2 * time.Minute) }
		if err := store.ReopenDeploymentMappingWorkItems(ctx, nil, nil); err != nil {
			t.Fatalf("ReopenDeploymentMappingWorkItems (nil skip-set): %v", err)
		}
		if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM fact_work_items WHERE scope_id LIKE 'git:boot-%' AND status = 'pending'`); got != totalItems {
			t.Fatalf("bootstrap nil-skip-set reopened %d/%d items", got, totalItems)
		}
		if got := f2LiveCount(t, ctx, database, `SELECT count(*) FROM deferred_maintenance_reopen_owed`); got != 0 {
			t.Fatalf("bootstrap nil-skip-set wrote %d owed rows, want 0", got)
		}
	})
}

func waitForBlockedBackend(t *testing.T, ctx context.Context, observer *sql.DB, blockerPID int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := observer.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("poll blocked backends: %v", err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for contender to block behind pid %d", blockerPID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
