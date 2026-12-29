// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMigration545DropRetiredSupplyChainAuditAndSupportsDirtyLive proves
// #12921 Wave 4 (migration 545) against live PostgreSQL 18:
//   - both retired tables and the mark-dirty function are absent after full
//     bootstrap and re-apply is idempotent,
//   - both 338 dirty triggers are absent on the partitioned fact_records
//     parent and on every leaf partition,
//   - the surviving fact_records triggers stay intact,
//   - inserting and updating a fact_records row succeeds cleanly with no
//     dirty mark left behind,
//   - a seeded partitioned table in an isolated schema loses only its
//     partition copies of the two triggers.
func TestMigration545DropRetiredSupplyChainAuditAndSupportsDirtyLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	db := openClaimDeadlockProofDB(t, dsn, 4)

	if err := execBaselineForTest(ctx, db); err != nil {
		t.Fatalf("re-apply migration 545: %v", err)
	}

	t.Run("catalog_state", func(t *testing.T) {
		assertMigration545CatalogState(t, ctx, db)
	})
	t.Run("fact_records_write", func(t *testing.T) {
		assertMigration545FactRecordsWrite(t, ctx, db)
	})
	t.Run("partitioned_triggers_in_isolated_schema", func(t *testing.T) {
		assertMigration545DropsPartitionTriggers(t, ctx, db)
	})
}

func assertMigration545CatalogState(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, table := range []string{
		"supply_chain_impact_finding_supports_dirty",
		"supply_chain_impact_winners_audit_sweep",
	} {
		var absent bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass(format('%I.%I', current_schema(), $1::text)) IS NULL`, table).Scan(&absent); err != nil {
			t.Fatalf("check %s absence: %v", table, err)
		}
		if !absent {
			t.Fatalf("%s still exists after migration 545", table)
		}
	}
	// The supports backfill marker table is preserved for #12366 and the
	// Stage 2B-1 owner-scope v2 markers.
	var backfillPresent bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass(format('%I.supply_chain_impact_finding_supports_backfill', current_schema())) IS NOT NULL`).Scan(&backfillPresent); err != nil {
		t.Fatalf("check supports backfill presence: %v", err)
	}
	if !backfillPresent {
		t.Fatal("supply_chain_impact_finding_supports_backfill missing after migration 545")
	}
	var fnAbsent bool
	if err := db.QueryRowContext(ctx, `SELECT to_regprocedure(format('%I.supply_chain_impact_finding_supports_mark_dirty()', current_schema())) IS NULL`).Scan(&fnAbsent); err != nil {
		t.Fatalf("check mark-dirty function absence: %v", err)
	}
	if !fnAbsent {
		t.Fatal("supply_chain_impact_finding_supports_mark_dirty() still exists after migration 545")
	}
	got := listUserTriggersForTable(t, ctx, db, "fact_records", true)
	want := []string{
		"fact_records_legacy_container_image_identity_cutover_guard_row",
		"fact_records_reject_container_image_identity_v2",
		"fact_records_reject_supply_chain_impact_finding",
		"package_manifest_consumption_keys_dirty_delete",
		"package_manifest_consumption_keys_dirty_insert",
		"package_manifest_consumption_keys_dirty_update",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("fact_records (parent+leaves) distinct user triggers = %v, want %v", got, want)
	}
}

func assertMigration545FactRecordsWrite(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	suffix := fmt.Sprintf("545-%d", now.UnixNano())
	scopeID := "scope:" + suffix
	genID := "generation:" + suffix
	factID := "fact-" + suffix
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)`, scopeID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status, activated_at
) VALUES ($1, $2, 'snapshot', FALSE, $3, $3, 'active', $3)`, genID, scopeID, now); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $1, '1.0.0', 'synthetic', $1, $4, $4, false, '{}'::jsonb)`, factID, scopeID, genID, now); err != nil {
		t.Fatalf("insert fact_records row after 545: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE fact_records SET payload = '{"updated":true}'::jsonb WHERE fact_id = $1`, factID); err != nil {
		t.Fatalf("update fact_records row after 545: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE fact_id = $1`, factID); err != nil {
		t.Fatalf("clean up fact_records row: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = $1`, genID); err != nil {
		t.Fatalf("clean up generation row: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID); err != nil {
		t.Fatalf("clean up scope row: %v", err)
	}
}

func assertMigration545DropsPartitionTriggers(t *testing.T, ctx context.Context, adminDB *sql.DB) {
	t.Helper()
	subSchema := fmt.Sprintf("eshu_545_part_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(subSchema)); err != nil {
		t.Fatalf("create partitioned-trigger schema: %v", err)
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
	// Seed the leaf before the parent and ATTACH it, so leaf.oid <
	// parent.oid: an unordered trigger drop would visit the cloned leaf
	// trigger first and fail with SQLSTATE 2BP01, which makes this fixture
	// sensitive to migration 545's parent-first ORDER BY.
	for _, stmt := range []string{
		`CREATE TABLE fact_records_pre_leaf (fact_id TEXT, domain_family TEXT)`,
		`CREATE TABLE fact_records (fact_id TEXT, domain_family TEXT) PARTITION BY LIST (domain_family)`,
		`ALTER TABLE fact_records ATTACH PARTITION fact_records_pre_leaf FOR VALUES IN ('code')`,
		`CREATE TABLE fact_records_supply_chain PARTITION OF fact_records FOR VALUES IN ('supply_chain')`,
		`CREATE TABLE supply_chain_impact_finding_supports_dirty (scope_id TEXT PRIMARY KEY)`,
		`CREATE TABLE supply_chain_impact_winners_audit_sweep (singleton SMALLINT PRIMARY KEY)`,
		`CREATE FUNCTION supply_chain_impact_finding_supports_mark_dirty() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`,
		`CREATE FUNCTION fact_records_control_mark() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`,
		`CREATE TRIGGER supply_chain_impact_finding_supports_dirty_insert AFTER INSERT ON fact_records FOR EACH ROW EXECUTE FUNCTION supply_chain_impact_finding_supports_mark_dirty()`,
		`CREATE TRIGGER supply_chain_impact_finding_supports_dirty_update AFTER UPDATE ON fact_records FOR EACH ROW EXECUTE FUNCTION supply_chain_impact_finding_supports_mark_dirty()`,
		`CREATE TRIGGER fact_records_control_trigger AFTER INSERT ON fact_records FOR EACH ROW EXECUTE FUNCTION fact_records_control_mark()`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed partitioned fixture %q: %v", stmt, err)
		}
	}
	var leafBeforeParent bool
	if err := conn.QueryRowContext(ctx, `
SELECT (SELECT c.oid FROM pg_class AS c JOIN pg_namespace AS n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = 'fact_records_pre_leaf')
     < (SELECT c.oid FROM pg_class AS c JOIN pg_namespace AS n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relname = 'fact_records')`).Scan(&leafBeforeParent); err != nil {
		t.Fatalf("check leaf oid ordering: %v", err)
	}
	if !leafBeforeParent {
		t.Fatal("pre-existing leaf oid is not below the parent oid: the fixture cannot detect an unordered drop")
	}
	if _, err := conn.ExecContext(ctx, migration545SQL); err != nil {
		t.Fatalf("apply 545 against partitioned fixture: %v", err)
	}
	// Re-apply is idempotent on the same fixture.
	if _, err := conn.ExecContext(ctx, migration545SQL); err != nil {
		t.Fatalf("re-apply 545 against partitioned fixture: %v", err)
	}
	var remaining int
	if err := conn.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger AS tg
JOIN pg_class AS c ON c.oid = tg.tgrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema() AND NOT tg.tgisinternal
  AND tg.tgname IN ('supply_chain_impact_finding_supports_dirty_insert', 'supply_chain_impact_finding_supports_dirty_update')`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining dirty triggers: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("remaining dirty triggers (parent+partitions) = %d, want 0", remaining)
	}
	var tables int
	if err := conn.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename IN ('supply_chain_impact_finding_supports_dirty', 'supply_chain_impact_winners_audit_sweep'))`).Scan(&tables); err != nil {
		t.Fatalf("count remaining dropped tables: %v", err)
	}
	if tables != 0 {
		t.Fatalf("remaining dropped tables = %d, want 0", tables)
	}
	// The surviving control trigger must stay on the parent and both leaves.
	var control int
	if err := conn.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger AS tg
JOIN pg_class AS c ON c.oid = tg.tgrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema() AND NOT tg.tgisinternal
  AND tg.tgname = 'fact_records_control_trigger'`).Scan(&control); err != nil {
		t.Fatalf("count surviving control triggers: %v", err)
	}
	if control != 3 {
		t.Fatalf("surviving control triggers (parent+partitions) = %d, want 3", control)
	}
	var fnAbsent bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regprocedure(format('%I.supply_chain_impact_finding_supports_mark_dirty()', current_schema())) IS NULL`).Scan(&fnAbsent); err != nil {
		t.Fatalf("check mark-dirty function absence in sub-schema: %v", err)
	}
	if !fnAbsent {
		t.Fatal("supply_chain_impact_finding_supports_mark_dirty() still exists in the isolated schema after migration 545")
	}
}

// migration545SQL is the frozen pre-squash 545 drop block, replayed
// verbatim below (Wave 2A folded 545 into 001_baseline.sql, whose
// full-catalog form cannot apply to this subtest's minimal partitioned
// fixture: its statements reference columns the fixture deliberately
// omits). Every drop is schema-qualified via current_schema() and
// catalog-guarded; parent triggers drop before partition clones.
const migration545SQL = `
DO $migration$
DECLARE
    v_schema TEXT := current_schema();
    v_parent REGCLASS;
    v_rec    RECORD;
    v_fn     TEXT;
BEGIN
    v_parent := to_regclass(format('%I.fact_records', v_schema));
    IF v_parent IS NOT NULL THEN
        FOR v_rec IN
            SELECT c.relname AS relname, t.tgname::text AS tgname
            FROM pg_trigger AS t
            JOIN pg_class AS c ON c.oid = t.tgrelid
            JOIN pg_namespace AS n ON n.oid = c.relnamespace
            WHERE n.nspname = v_schema
              AND NOT t.tgisinternal
              AND t.tgparentid = 0
              AND t.tgname IN (
                  'supply_chain_impact_finding_supports_dirty_insert',
                  'supply_chain_impact_finding_supports_dirty_update'
              )
              AND (
                  t.tgrelid = v_parent
                  OR t.tgrelid IN (
                      SELECT inhrelid FROM pg_inherits WHERE inhparent = v_parent
                  )
              )
            ORDER BY (t.tgrelid = v_parent) DESC, c.relname, t.tgname
        LOOP
            EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I.%I', v_rec.tgname, v_schema, v_rec.relname);
        END LOOP;
    END IF;

    FOREACH v_fn IN ARRAY ARRAY[
        'supply_chain_impact_finding_supports_mark_dirty'
    ] LOOP
        IF to_regprocedure(format('%I.%I()', v_schema, v_fn)) IS NOT NULL THEN
            EXECUTE format('DROP FUNCTION IF EXISTS %I.%I()', v_schema, v_fn);
        END IF;
    END LOOP;

    IF to_regclass(format('%I.supply_chain_impact_finding_supports_dirty', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.supply_chain_impact_finding_supports_dirty', v_schema);
    END IF;

    IF to_regclass(format('%I.supply_chain_impact_winners_audit_sweep', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.supply_chain_impact_winners_audit_sweep', v_schema);
    END IF;
END;
$migration$;
`
