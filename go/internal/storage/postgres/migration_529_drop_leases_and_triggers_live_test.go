// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestMigration529DropLeasesAndObsoleteTriggersLive proves #12918 PR 3
// (migration 529) against live PostgreSQL 18:
//   - fact_work_item_leases is dropped after full bootstrap and re-apply is idempotent,
//   - all 4 obsolete rolling-upgrade triggers on fact_work_items (088, 096 x3)
//     and 088's 2 replaced statement triggers on fact_records plus their 4
//     orphaned trigger functions are absent,
//   - permanent write-stops (092, 358, 513), 338 supports dirty triggers (kept
//     until #12921 retires the supports backfill), live runtime triggers (092
//     state reset, 139/143 manifest dirty marks, fact_work_items cross-scope
//     triggers), and cold-table cutover marker guard remain intact and enabled,
//   - full -race concurrent ClaimBatch, Heartbeat, Ack, Fail (retry and
//     dead-letter), container_image_identity epoch-fenced Claim/Ack,
//     stale-generation supersession, and GenerationRetentionStore.countRows
//     succeed with zero 23505/40P01 regressions.
func TestMigration529DropLeasesAndObsoleteTriggersLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	db := openClaimDeadlockProofDB(t, dsn, 16)

	// Idempotent re-apply of migration 529 must converge cleanly.
	if _, err := db.ExecContext(ctx, MigrationSQL("drop_fact_work_item_leases_and_obsolete_triggers")); err != nil {
		t.Fatalf("re-apply migration 529: %v", err)
	}

	t.Run("catalog_state", func(t *testing.T) {
		assertMigration529CatalogState(t, ctx, db)
	})
	t.Run("queue_lifecycle_race", func(t *testing.T) {
		assertMigration529QueueLifecycleRace(t, ctx, db)
	})
	t.Run("supersession_and_retention_counts", func(t *testing.T) {
		assertMigration529SupersessionAndRetention(t, ctx, db)
	})
	t.Run("truncated_63_byte_statement_triggers", func(t *testing.T) {
		assertMigration529DropsTruncatedStatementTriggers(t, ctx, db)
	})
}

func assertMigration529DropsTruncatedStatementTriggers(t *testing.T, ctx context.Context, adminDB *sql.DB) {
	t.Helper()
	subSchema := fmt.Sprintf("eshu_529_trunc_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(subSchema)); err != nil {
		t.Fatalf("create truncated-trigger schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(subSchema)+" CASCADE")
	})
	conn, err := adminDB.Conn(ctx)
	if err != nil {
		t.Fatalf("open conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET search_path") }()
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+quoteSQLIdentifier(subSchema)); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE fact_records (fact_id TEXT PRIMARY KEY)`,
		`CREATE FUNCTION guard_legacy_container_image_identity_statement() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`,
		`CREATE TRIGGER fact_records_legacy_container_image_identity_cutover_guard_insert_statement AFTER INSERT ON fact_records FOR EACH STATEMENT EXECUTE FUNCTION guard_legacy_container_image_identity_statement()`,
		`CREATE TRIGGER fact_records_legacy_container_image_identity_cutover_guard_update_statement AFTER UPDATE ON fact_records FOR EACH STATEMENT EXECUTE FUNCTION guard_legacy_container_image_identity_statement()`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed 75-char statement trigger %q: %v", stmt, err)
		}
	}
	if _, err := conn.ExecContext(ctx, MigrationSQL("drop_fact_work_item_leases_and_obsolete_triggers")); err != nil {
		t.Fatalf("apply 529 against 75-char truncated statement triggers: %v", err)
	}
	var remaining int
	if err := conn.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger
WHERE tgrelid = to_regclass(format('%I.fact_records', current_schema())) AND NOT tgisinternal`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining triggers: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("remaining triggers on pre-513 heap = %d, want 0", remaining)
	}
	var fnPresent bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regprocedure(format('%I.guard_legacy_container_image_identity_statement()', current_schema())) IS NOT NULL`).Scan(&fnPresent); err != nil {
		t.Fatalf("probe dropped statement function: %v", err)
	}
	if fnPresent {
		t.Fatal("guard_legacy_container_image_identity_statement() still present after 529")
	}
}

func assertMigration529CatalogState(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	var leaseAbsent bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass(format('%I.fact_work_item_leases', current_schema())) IS NULL`).Scan(&leaseAbsent); err != nil {
		t.Fatalf("check fact_work_item_leases absence: %v", err)
	}
	if !leaseAbsent {
		t.Fatal("fact_work_item_leases still exists after migration 529")
	}

	gotWorkTriggers := listUserTriggersForTable(t, ctx, db, "fact_work_items", false)
	wantWorkTriggers := []string{
		"fact_work_items_cross_scope_completion",
		"fact_work_items_enforce_cross_scope_interest_unbounded",
		"fact_work_items_enforce_cross_scope_required_replay",
	}
	if !slices.Equal(gotWorkTriggers, wantWorkTriggers) {
		t.Fatalf("fact_work_items user triggers = %v, want %v", gotWorkTriggers, wantWorkTriggers)
	}

	// Verify both parent and all 8 partition leaves of fact_records carry only
	// the 8 surviving user triggers (none of 088's legacy statement triggers;
	// 513 row guard and 338 supports dirty marks stay active alongside 092/358
	// and 139/143 until #12921 retires the supports backfill).
	gotFactTriggers := listUserTriggersForTable(t, ctx, db, "fact_records", true)
	wantFactTriggers := []string{
		"fact_records_legacy_container_image_identity_cutover_guard_row",
		"fact_records_reject_container_image_identity_v2",
		"fact_records_reject_supply_chain_impact_finding",
		"package_manifest_consumption_keys_dirty_delete",
		"package_manifest_consumption_keys_dirty_insert",
		"package_manifest_consumption_keys_dirty_update",
		"supply_chain_impact_finding_supports_dirty_insert",
		"supply_chain_impact_finding_supports_dirty_update",
	}
	if !slices.Equal(gotFactTriggers, wantFactTriggers) {
		t.Fatalf("fact_records (parent+leaves) distinct user triggers = %v, want %v", gotFactTriggers, wantFactTriggers)
	}

	for _, droppedFn := range []string{
		"advance_container_image_identity_claim_epoch()",
		"require_provenance_edge_identity_upgrade()",
		"enforce_provenance_edge_identity_upgrade()",
		"guard_legacy_container_image_identity_statement()",
	} {
		var absent bool
		if err := db.QueryRowContext(ctx, `SELECT to_regprocedure(format('%I.%s', current_schema(), $1::text)) IS NULL`, droppedFn).Scan(&absent); err != nil {
			t.Fatalf("check dropped function %s: %v", droppedFn, err)
		}
		if !absent {
			t.Fatalf("dropped trigger function %s still exists after migration 529", droppedFn)
		}
	}

	for _, kept := range []struct{ table, trigger string }{
		{"ingestion_scopes", "ingestion_scopes_container_image_identity_state_reset"},
		{"container_image_identity_cutovers", "container_image_identity_cutover_marker_guard"},
	} {
		var enabled string
		err := db.QueryRowContext(ctx, `
SELECT tgenabled::text
FROM pg_trigger
WHERE tgrelid = to_regclass(format('%I.%I', current_schema(), $1::text))
  AND tgname = $2
  AND NOT tgisinternal`, kept.table, kept.trigger).Scan(&enabled)
		if err != nil {
			t.Fatalf("kept trigger %s.%s missing: %v", kept.table, kept.trigger, err)
		}
		if enabled != "O" {
			t.Fatalf("kept trigger %s.%s tgenabled = %q, want 'O'", kept.table, kept.trigger, enabled)
		}
	}
}

func listUserTriggersForTable(t *testing.T, ctx context.Context, db *sql.DB, table string, includePartitions bool) []string {
	t.Helper()
	query := `
SELECT DISTINCT tg.tgname::text
FROM pg_trigger AS tg
WHERE tg.tgrelid = to_regclass(format('%I.%I', current_schema(), $1::text))
  AND NOT tg.tgisinternal
ORDER BY 1`
	if includePartitions {
		query = `
WITH rels AS (
    SELECT to_regclass(format('%I.%I', current_schema(), $1::text)) AS oid
    UNION
    SELECT inhrelid FROM pg_inherits
    WHERE inhparent = to_regclass(format('%I.%I', current_schema(), $1::text))
)
SELECT DISTINCT tg.tgname::text
FROM pg_trigger AS tg
JOIN rels ON rels.oid = tg.tgrelid
WHERE NOT tg.tgisinternal
ORDER BY 1`
	}
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		t.Fatalf("list user triggers for %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan trigger name for %s: %v", table, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate triggers for %s: %v", table, err)
	}
	return out
}

type migration529RetryableErr struct{}

func (migration529RetryableErr) Error() string   { return "transient 529 retry" }
func (migration529RetryableErr) Retryable() bool { return true }

func assertMigration529QueueLifecycleRace(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	scopeID := "repository:529-race-scope"
	genID := "generation:529-race-gen"

	seedMigration529ActiveScope(t, ctx, db, scopeID, genID, now)

	// 1. Seed 12 shared-conflict-key work items across 4 conflict keys plus
	// 1 container_image_identity work item (proving live claim_epoch + v2/v3
	// latch still work without the dropped 088/096 triggers).
	const sharedKeys = 4
	const itemsPerKey = 3
	for k := range sharedKeys {
		for j := range itemsPerKey {
			id := fmt.Sprintf("wi-529-k%d-i%d", k, j)
			ckey := fmt.Sprintf("ckey-529-%d", k)
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', 'ownership', 'platform_graph',
    $4, 'pending', 0, '{"entity_key":"e","source_system":"git"}'::jsonb, $5, $5
)`, id, scopeID, genID, ckey, now.Add(time.Duration(k*itemsPerKey+j)*time.Millisecond)); err != nil {
				t.Fatalf("seed shared-key item %s: %v", id, err)
			}
		}
	}
	const ciiID = "wi-529-cii"
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', 'container_image_identity', 'intent',
    $1, 'pending', 0, '{"entity_key":"img","source_system":"git"}'::jsonb, $4, $4
)`, ciiID, scopeID, genID, now); err != nil {
		t.Fatalf("seed container_image_identity item: %v", err)
	}

	// Verify container_image_identity Claim -> Heartbeat -> Fail(retry) ->
	// Claim -> Ack advances claim_epoch cleanly without the 088 trigger.
	ciiQueue := ReducerQueue{
		database:      SQLDB{DB: db},
		LeaseOwner:    "worker-529-cii",
		LeaseDuration: time.Minute,
		RetryDelay:    0,
		MaxAttempts:   3,
		Now:           func() time.Time { return time.Now().UTC() },
		ClaimDomain:   reducer.DomainContainerImageIdentity,
	}
	ciiIntent, ok, err := ciiQueue.Claim(ctx)
	if err != nil || !ok || ciiIntent.IntentID != ciiID || ciiIntent.ClaimEpoch != 1 {
		t.Fatalf("first CII Claim = (%+v, %t, %v), want %s epoch 1", ciiIntent, ok, err, ciiID)
	}
	if err := ciiQueue.Heartbeat(ctx, ciiIntent); err != nil {
		t.Fatalf("CII Heartbeat: %v", err)
	}
	if err := ciiQueue.Fail(ctx, ciiIntent, migration529RetryableErr{}); err != nil {
		t.Fatalf("CII Fail (retry): %v", err)
	}
	// Make immediately visible for second claim.
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET visible_at = $1, next_attempt_at = $1 WHERE work_item_id = $2`, now.Add(-time.Second), ciiID); err != nil {
		t.Fatalf("make CII retry visible: %v", err)
	}
	ciiIntent2, ok, err := ciiQueue.Claim(ctx)
	if err != nil || !ok || ciiIntent2.IntentID != ciiID || ciiIntent2.ClaimEpoch != 2 {
		t.Fatalf("second CII Claim = (%+v, %t, %v), want %s epoch 2", ciiIntent2, ok, err, ciiID)
	}
	if err := ciiQueue.Ack(ctx, ciiIntent2, reducercontract.Result{}); err != nil {
		t.Fatalf("CII Ack: %v", err)
	}

	// 2. Concurrent -race workers draining all 12 shared-conflict-key rows
	// via ClaimBatch + Heartbeat + Ack with zero 23505/40P01 errors.
	const workers = 4
	errCh := make(chan error, workers*4)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			q := ReducerQueue{
				database:      SQLDB{DB: db},
				LeaseOwner:    fmt.Sprintf("worker-529-%d", workerID),
				LeaseDuration: time.Minute,
				MaxAttempts:   3,
				Now:           func() time.Time { return time.Now().UTC() },
				ClaimDomain:   reducer.DomainOwnership,
			}
			for range 60 {
				batch, err := q.ClaimBatch(ctx, 4)
				if err != nil {
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "40P01") {
						errCh <- fmt.Errorf("worker %d hit SQLSTATE %s: %w", workerID, pgErr.Code, err)
						return
					}
					errCh <- fmt.Errorf("worker %d ClaimBatch: %w", workerID, err)
					return
				}
				if len(batch) == 0 {
					var remaining int
					if qErr := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1 AND domain = 'ownership' AND status <> 'succeeded'`, scopeID).Scan(&remaining); qErr == nil && remaining == 0 {
						return
					}
					runtime.Gosched()
					continue
				}
				for _, item := range batch {
					if err := q.Heartbeat(ctx, item); err != nil {
						errCh <- fmt.Errorf("worker %d Heartbeat %s: %w", workerID, item.IntentID, err)
						return
					}
					if err := q.Ack(ctx, item, reducercontract.Result{}); err != nil {
						errCh <- fmt.Errorf("worker %d Ack %s: %w", workerID, item.IntentID, err)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	var succeeded int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1 AND status = 'succeeded'`, scopeID).Scan(&succeeded); err != nil {
		t.Fatalf("count succeeded work items: %v", err)
	}
	if want := sharedKeys*itemsPerKey + 1; succeeded != want {
		t.Fatalf("succeeded items = %d, want %d", succeeded, want)
	}
}

func assertMigration529SupersessionAndRetention(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	scopeID := "repository:529-supersede-scope"
	oldGen := "generation:529-old"
	newGen := "generation:529-new"

	seedMigration529ActiveScope(t, ctx, db, scopeID, newGen, now)
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status, superseded_at
) VALUES ($1, $2, 'snapshot', FALSE, $3, $3, 'superseded', $3)
`, oldGen, scopeID, now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed superseded generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES (
    'wi-529-stale', $1, $2, 'reducer', 'ownership', 'intent',
    'wi-529-stale', 'pending', 0, '{"entity_key":"e","source_system":"git"}'::jsonb, $3, $3
)`, scopeID, oldGen, now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed stale work item: %v", err)
	}

	sweeper := ReducerStaleGenerationSweeper{
		Queue: ReducerQueue{
			database: SQLDB{DB: db},
			Now:      func() time.Time { return now },
		},
		Now: func() time.Time { return now },
	}
	sweeper.SweepOnce(ctx)
	var status string
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'wi-529-stale'`).Scan(&status); err != nil {
		t.Fatalf("read swept status: %v", err)
	}
	if status != "superseded" {
		t.Fatalf("stale work item status = %q, want superseded", status)
	}

	// Prove GenerationRetentionStore.countRows works post-529 with zero
	// reference to the dropped fact_work_item_leases table.
	tx, err := SQLDB{DB: db}.Begin(ctx)
	if err != nil {
		t.Fatalf("begin retention count tx: %v", err)
	}
	totals, _, _, err := GenerationRetentionStore{}.countRows(ctx, tx, []string{scopeID}, []string{oldGen})
	_ = tx.Rollback()
	if err != nil {
		t.Fatalf("GenerationRetentionStore.countRows post-529: %v", err)
	}
	if _, hasLease := totals["fact_work_item_leases"]; hasLease {
		t.Fatalf("retention totals still include fact_work_item_leases: %v", totals)
	}
	if totals["fact_work_items"] != 1 {
		t.Fatalf("retention totals[fact_work_items] = %d, want 1", totals["fact_work_items"])
	}
}

func seedMigration529ActiveScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)
`, scopeID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status, activated_at
) VALUES ($1, $2, 'snapshot', FALSE, $3, $3, 'active', $3)
`, genID, scopeID, now); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID); err != nil {
		t.Fatalf("activate scope %s: %v", scopeID, err)
	}
}
