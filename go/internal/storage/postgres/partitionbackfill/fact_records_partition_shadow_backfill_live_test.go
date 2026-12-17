// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/partitionbackfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	partitionShadowLockClass int32 = 5318
	partitionShadowLockID    int32 = 11945
)

// partitionShadowSeedKinds pins one mapped fact_kind per domain family for
// the end-to-end proof; every kind inserts with a '{}' payload through the
// production row triggers.
var partitionShadowSeedKinds = map[string]string{
	"code":               "file",
	"documentation":      "documentation_source",
	"cloud_infra":        "collector-aws-cloud.snapshot",
	"identity_secrets":   "aws_iam_permission",
	"kubernetes_runtime": "kubernetes_live.namespace",
	"supply_chain":       "package_registry.package",
	"operations":         "incident.record",
	"reducer_derived":    "reducer_workload_identity",
}

var partitionShadowFamilies = []string{
	"code",
	"documentation",
	"cloud_infra",
	"identity_secrets",
	"kubernetes_runtime",
	"supply_chain",
	"operations",
	"reducer_derived",
}

// applyPartitionBackfillBootstrapPreCutover replays the migration prefix
// the online backfill proves: everything before the 522 cutover, never
// the cutover itself (a full bootstrap would partition fact_records and
// drop the shadow this proof copies from). Public-only definitions apply
// on public bootstraps and skip on isolated ones, exactly like
// ApplyBootstrapWithoutContentSearchIndexes.
func applyPartitionBackfillBootstrapPreCutover(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read bootstrap schema: %v", err)
	}
	kept := make([]postgres.Definition, 0, 512)
	saw517b, sawCutover := false, false
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == "fact_records_partition_cutover" {
			sawCutover = true
			break
		}
		if def.Name == "fact_records_partition_delta_trigger" {
			saw517b = true
		}
		if def.PublicOnly && schema != "public" {
			continue
		}
		kept = append(kept, def)
	}
	if !sawCutover {
		t.Fatal("migration 522 fact_records_partition_cutover missing from bootstrap definitions")
	}
	if !saw517b {
		t.Fatal("migration 517b fact_records_partition_delta_trigger missing from bootstrap definitions")
	}
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, kept); err != nil {
		t.Fatalf("apply pre-522 bootstrap prefix: %v", err)
	}
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("probe live fact_records relkind: %v", err)
	}
	if relkind != "r" {
		t.Fatalf("live fact_records relkind = %q after pre-522 bootstrap, want heap 'r'", relkind)
	}
}

func openPartitionShadowLiveDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR4a live PG18 shadow-partition proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, "part_shadow_517", func(ctx context.Context, database *sql.DB) error {
		applyPartitionBackfillBootstrapPreCutover(t, ctx, database)
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read isolated schema: %v", err)
	}
	return ctx, db, schema
}

func seedPartitionShadowScopeGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', '{}'::jsonb)
		ON CONFLICT (scope_id) DO NOTHING`, scopeID, now); err != nil {
		t.Fatalf("seed ingestion_scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, now); err != nil {
		t.Fatalf("seed scope_generations: %v", err)
	}
}

func insertPartitionShadowFactRow(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, factID, kind, payload string) {
	t.Helper()
	family, err := facts.DomainFamilyForFactKind(kind)
	if err != nil {
		t.Fatalf("seed kind %q unmapped: %v", kind, err)
	}
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	if payload == "" {
		payload = "{}"
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1, $2, $3, $4, $5, $1, 'git', $1, $6, $6, FALSE, $7::jsonb)`,
		factID, scopeID, genID, kind, family, now, payload); err != nil {
		t.Fatalf("insert fact_record %s (%s): %v", factID, kind, err)
	}
}

func queryPartitionInt(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var value int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

func queryPartitionStrings(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %q: %v", query, err)
	}
	return values
}

// queryPartitionAttrDefs renders one relation's per-column default
// expressions (pg_attrdef) in physical order, for default parity between
// live fact_records and the shadow parent (Wave 25B P2 #11).
func queryPartitionAttrDefs(t *testing.T, ctx context.Context, db *sql.DB, relname string) []string {
	t.Helper()
	return queryPartitionStrings(t, ctx, db, `
SELECT a.attname || '=' || COALESCE(pg_get_expr(d.adbin, d.adrelid), '')
FROM pg_attribute a
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`, relname)
}

// dropPartitionShadowRole removes a proof role without leaking it in
// pg_roles (Wave 25B P3 #14): DROP ROLE fails while grants to the role
// remain ("some objects depend on it"), so schema and table grants are
// revoked and DROP OWNED BY runs before the drop, all before the isolated
// schema itself is dropped. Every step fails the test: a swallowed error
// here is a leaked role.
func dropPartitionShadowRole(t *testing.T, db *sql.DB, schema, role string) {
	t.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`REVOKE ALL ON SCHEMA ` + quoteLiveIdent(schema) + ` FROM ` + quoteLiveIdent(role),
		`REVOKE ALL ON ALL TABLES IN SCHEMA ` + quoteLiveIdent(schema) + ` FROM ` + quoteLiveIdent(role),
		`DROP OWNED BY ` + quoteLiveIdent(role),
		`DROP ROLE IF EXISTS ` + quoteLiveIdent(role),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("role cleanup %q: %v", stmt, err)
		}
	}
}

func TestFactRecordsPartitionShadowBackfillLive(t *testing.T) {
	ctx, db, schema := openPartitionShadowLiveDB(t)
	// createdRoles tracks every proof role this run creates so the final
	// subtest can prove each is gone. The check is per-run, never a
	// global pg_roles sweep: the proof database is shared with concurrent
	// runs whose roles are not this test's to judge.
	var createdRoles []string

	t.Run("shadow objects idempotent bootstrap", func(t *testing.T) {
		applyPartitionBackfillBootstrapPreCutover(t, ctx, db)
		leaves := queryPartitionStrings(t, ctx, db, `
			SELECT c.relname
			FROM pg_inherits i
			JOIN pg_class c ON c.oid = i.inhrelid
			JOIN pg_class p ON p.oid = i.inhparent
			WHERE p.relname = 'fact_records_partition_shadow'
			  AND p.relnamespace = current_schema()::regnamespace
			ORDER BY c.relname`)
		wantLeaves := make([]string, 0, 8)
		for _, family := range partitionShadowFamilies {
			wantLeaves = append(wantLeaves, "fact_records_partition_shadow_"+family)
		}
		sort.Strings(wantLeaves)
		if strings.Join(leaves, ",") != strings.Join(wantLeaves, ",") {
			t.Fatalf("shadow leaves = %v, want %v", leaves, wantLeaves)
		}
		if got := queryPartitionInt(t, ctx, db, `
			SELECT COUNT(*)
			FROM pg_class c
			JOIN pg_inherits i ON i.inhrelid = c.oid
			JOIN pg_class p ON p.oid = i.inhparent
			WHERE p.relname = 'fact_records_partition_shadow'
			  AND p.relnamespace = current_schema()::regnamespace
			  AND pg_get_expr(c.relpartbound, c.oid) ILIKE '%DEFAULT%'`); got != 0 {
			t.Fatalf("shadow has %d DEFAULT partitions, want 0", got)
		}
		if got := queryPartitionInt(t, ctx, db, `
			SELECT COUNT(*)
			FROM pg_class c
			JOIN pg_inherits i ON i.inhrelid = c.oid
			JOIN pg_class p ON p.oid = i.inhparent
			WHERE p.relname = 'fact_records_partition_shadow'
			  AND p.relnamespace = current_schema()::regnamespace
			  AND 'autovacuum_vacuum_scale_factor=0.02' = ANY (c.reloptions)
			  AND 'autovacuum_vacuum_insert_scale_factor=0.05' = ANY (c.reloptions)`); got != 8 {
			t.Fatalf("%d leaves carry 279 autovacuum reloptions, want 8", got)
		}
		var parentRelkind string
		if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records_partition_shadow'::regclass`).Scan(&parentRelkind); err != nil {
			t.Fatalf("probe shadow parent relkind: %v", err)
		}
		if parentRelkind != "p" {
			t.Fatalf("shadow parent relkind = %q, want 'p'", parentRelkind)
		}
		unique := queryPartitionStrings(t, ctx, db, `
			SELECT c.relname || ' ' || pg_get_constraintdef(o.oid)
			FROM pg_constraint o
			JOIN pg_class c ON c.oid = o.conindid
			WHERE o.conrelid = 'fact_records_partition_shadow'::regclass
			  AND o.contype IN ('p', 'u')`)
		if len(unique) != 1 || !strings.Contains(unique[0], "PRIMARY KEY (domain_family, fact_id)") {
			t.Fatalf("shadow unique constraints = %v, want sole PRIMARY KEY (domain_family, fact_id)", unique)
		}
		liveCols := queryPartitionStrings(t, ctx, db, `
			SELECT attname || ':' || attnotnull::text || ':' || pg_catalog.format_type(atttypid, atttypmod)
			FROM pg_attribute WHERE attrelid = 'fact_records'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
		shadowCols := queryPartitionStrings(t, ctx, db, `
			SELECT attname || ':' || attnotnull::text || ':' || pg_catalog.format_type(atttypid, atttypmod)
			FROM pg_attribute WHERE attrelid = 'fact_records_partition_shadow'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
		if strings.Join(liveCols, ",") != strings.Join(shadowCols, ",") {
			t.Fatalf("shadow columns differ from live:\nlive:   %v\nshadow: %v", liveCols, shadowCols)
		}
		liveDefs := queryPartitionAttrDefs(t, ctx, db, "fact_records")
		shadowDefs := queryPartitionAttrDefs(t, ctx, db, "fact_records_partition_shadow")
		if strings.Join(liveDefs, ",") != strings.Join(shadowDefs, ",") {
			t.Fatalf("shadow column defaults differ from live:\nlive:   %v\nshadow: %v", liveDefs, shadowDefs)
		}
		if got := queryPartitionInt(t, ctx, db, `
			SELECT COUNT(*) FROM pg_trigger
			WHERE tgrelid = 'fact_records'::regclass AND NOT tgisinternal
			  AND tgname = 'fact_records_partition_delta_capture_trg'`); got != 1 {
			t.Fatalf("delta capture triggers on fact_records = %d, want 1", got)
		}
		var secdef bool
		var searchPath string
		if err := db.QueryRowContext(ctx, `
			SELECT prosecdef, COALESCE(proconfig::text, '')
			FROM pg_proc WHERE proname = 'fact_records_capture_partition_delta'
			  AND pronamespace = current_schema()::regnamespace`).Scan(&secdef, &searchPath); err != nil {
			t.Fatalf("probe capture function: %v", err)
		}
		if !secdef {
			t.Fatal("fact_records_capture_partition_delta is not SECURITY DEFINER")
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM pg_namespace WHERE nspname = 'eshu_partition_stage'`); got != 0 {
			t.Fatalf("eshu_partition_stage exists in isolated schema %q, want absent (public branch only)", schema)
		}
	})

	t.Run("least privilege delta capture", func(t *testing.T) {
		role := fmt.Sprintf("eshu_zz_pshadow_%d", time.Now().UnixNano())
		if _, err := db.ExecContext(ctx, `CREATE ROLE `+quoteLiveIdent(role)+` NOLOGIN`); err != nil {
			t.Fatalf("create restricted role: %v", err)
		}
		createdRoles = append(createdRoles, role)
		t.Cleanup(func() { dropPartitionShadowRole(t, db, schema, role) })
		for _, grant := range []string{
			`GRANT USAGE ON SCHEMA ` + quoteLiveIdent(schema) + ` TO ` + quoteLiveIdent(role),
			`GRANT INSERT, UPDATE, SELECT ON fact_records TO ` + quoteLiveIdent(role),
		} {
			if _, err := db.ExecContext(ctx, grant); err != nil {
				t.Fatalf("grant %q: %v", grant, err)
			}
		}
		var canInsertDelta bool
		if err := db.QueryRowContext(ctx, `SELECT has_table_privilege($1, 'fact_records_partition_delta', 'INSERT')`, role).Scan(&canInsertDelta); err != nil {
			t.Fatalf("probe delta privilege: %v", err)
		}
		if canInsertDelta {
			t.Fatal("restricted role can INSERT fact_records_partition_delta, want zero privileges")
		}
		seedPartitionShadowScopeGen(t, ctx, db, "scope-lp", "gen-lp")
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open session conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, `SET ROLE `+quoteLiveIdent(role)); err != nil {
			t.Fatalf("SET ROLE: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `RESET ROLE`) }()
		now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ('lp-fact-1', 'scope-lp', 'gen-lp', 'file', 'code', 'lp-fact-1', 'git', 'lp-fact-1', $1, $1, FALSE, '{}'::jsonb)`, now); err != nil {
			t.Fatalf("restricted INSERT (want zero 42501): %v", err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE fact_records SET payload = '{"lp":true}'::jsonb WHERE fact_id = 'lp-fact-1'`); err != nil {
			t.Fatalf("restricted UPDATE (want zero 42501): %v", err)
		}
		if _, err := conn.ExecContext(ctx, `RESET ROLE`); err != nil {
			t.Fatalf("RESET ROLE: %v", err)
		}
		ops := queryPartitionStrings(t, ctx, db, `SELECT op FROM fact_records_partition_delta ORDER BY seq ASC`)
		if len(ops) < 2 || ops[len(ops)-2] != "I" || ops[len(ops)-1] != "U" {
			t.Fatalf("delta tail = %v, want [... I U] from the restricted writer", ops)
		}
	})

	t.Run("unprivileged trigger attach refused", func(t *testing.T) {
		// Wave 25B P0 #1: the capture function is SECURITY DEFINER with
		// its schema bound statically and EXECUTE revoked from PUBLIC,
		// so an unprivileged role can never attach it to its own table
		// while the pre-cutover trigger keeps firing (proven above).
		role := fmt.Sprintf("eshu_zz_pshadow_attach_%d", time.Now().UnixNano())
		if _, err := db.ExecContext(ctx, `CREATE ROLE `+quoteLiveIdent(role)+` NOLOGIN`); err != nil {
			t.Fatalf("create unprivileged role: %v", err)
		}
		createdRoles = append(createdRoles, role)
		t.Cleanup(func() { dropPartitionShadowRole(t, db, schema, role) })
		if _, err := db.ExecContext(ctx, `GRANT USAGE ON SCHEMA `+quoteLiveIdent(schema)+` TO `+quoteLiveIdent(role)); err != nil {
			t.Fatalf("grant schema usage: %v", err)
		}
		var canExecute bool
		if err := db.QueryRowContext(ctx, `SELECT has_function_privilege($1, $2, 'EXECUTE')`, role, schema+`.fact_records_capture_partition_delta()`).Scan(&canExecute); err != nil {
			t.Fatalf("probe function privilege: %v", err)
		}
		if canExecute {
			t.Fatal("unprivileged role can EXECUTE fact_records_capture_partition_delta, want revoked from PUBLIC")
		}
		var prosrc string
		if err := db.QueryRowContext(ctx, `
SELECT prosrc FROM pg_proc
WHERE proname = 'fact_records_capture_partition_delta'
  AND pronamespace = current_schema()::regnamespace`).Scan(&prosrc); err != nil {
			t.Fatalf("read capture function body: %v", err)
		}
		if strings.Contains(prosrc, "TG_TABLE_SCHEMA") || strings.Contains(prosrc, "EXECUTE") {
			t.Fatalf("capture function body still routes dynamically:\n%s", prosrc)
		}
		// format() %I quotes only when the schema name needs it, so strip
		// quotes before pinning the static qualifier.
		unquoted := strings.ReplaceAll(prosrc, `"`, "")
		if !strings.Contains(unquoted, schema+".fact_records_partition_delta") {
			t.Fatalf("capture function body lacks the static %q delta-table qualifier:\n%s", schema, prosrc)
		}
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open session conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, `SET ROLE `+quoteLiveIdent(role)); err != nil {
			t.Fatalf("SET ROLE: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `RESET ROLE`) }()
		if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE attach_probe (id integer)`); err != nil {
			t.Fatalf("unprivileged CREATE TEMP TABLE: %v", err)
		}
		_, err = conn.ExecContext(ctx, `CREATE TRIGGER attach_probe_trg
AFTER INSERT ON attach_probe FOR EACH ROW
EXECUTE FUNCTION `+quoteLiveIdent(schema)+`.fact_records_capture_partition_delta()`)
		if err == nil {
			t.Fatal("unprivileged CREATE TRIGGER on the capture function succeeded, want SQLSTATE 42501")
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("unprivileged CREATE TRIGGER error = %v, want SQLSTATE 42501", err)
		}
	})

	t.Run("advisory leadership key", func(t *testing.T) {
		holder, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open holder conn: %v", err)
		}
		defer func() { _ = holder.Close() }()
		var first bool
		if err := holder.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, partitionShadowLockClass, partitionShadowLockID).Scan(&first); err != nil {
			t.Fatalf("first advisory lock: %v", err)
		}
		if !first {
			t.Fatal("pg_try_advisory_lock(5318, 11945) = false, want true")
		}
		// A separate pool guarantees a separate session: db.Conn on the
		// shared pool could reuse the holder's connection and re-enter.
		dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		contender, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open contender pool: %v", err)
		}
		defer func() { _ = contender.Close() }()
		var contended bool
		if err := contender.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, $2)`, partitionShadowLockClass, partitionShadowLockID).Scan(&contended); err != nil {
			t.Fatalf("second advisory lock: %v", err)
		}
		if contended {
			t.Fatal("second pg_try_advisory_lock(5318, 11945) = true, want false (leadership serializes)")
		}
		if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_unlock($1, $2)`, partitionShadowLockClass, partitionShadowLockID); err != nil {
			t.Fatalf("advisory unlock: %v", err)
		}
	})

	t.Run("fail closed without shadow", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		empty := postgresproof.OpenIsolatedSchema(t, dsn, "part_shadow_empty", func(context.Context, *sql.DB) error { return nil })
		if _, err := partitionbackfill.RunPass(ctx, postgres.SQLDB{DB: empty}, partitionbackfill.Config{}); err == nil {
			t.Fatal("backfill pass on schema without 517 = nil error, want fail-closed")
		} else if !strings.Contains(err.Error(), "fact_records") {
			t.Fatalf("backfill pass error = %q, want it to name fact_records", err.Error())
		}
	})

	t.Run("end to end three phases", func(t *testing.T) {
		ctx, db, schema := openPartitionShadowLiveDB(t)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-e2e", "gen-e2e")
		for _, family := range partitionShadowFamilies {
			kind := partitionShadowSeedKinds[family]
			for i := 0; i < 5; i++ {
				insertPartitionShadowFactRow(t, ctx, db, "scope-e2e", "gen-e2e", fmt.Sprintf("e2e-%s-%02d", family, i), kind, "")
			}
		}
		store := postgres.SQLDB{DB: db}
		small := partitionbackfill.Config{BatchSize: 7, MaxBatches: 2, DeltaBatchSize: 5}
		for i := 0; i < 2; i++ {
			if report, err := partitionbackfill.RunPass(ctx, store, small); err != nil {
				t.Fatalf("priming pass %d: %v", i, err)
			} else if report.Phase != "copy" {
				t.Fatalf("priming pass %d phase = %q, want copy (mid-copy interleave)", i, report.Phase)
			}
		}
		// Interleave concurrent live mutations mid-copy: behind-cursor
		// inserts the keyset scan already passed, ahead-cursor inserts,
		// updates, and deletes that must never resurrect.
		insertPartitionShadowFactRow(t, ctx, db, "scope-e2e", "gen-e2e", "000-e2e-behind-00", "file", "")
		insertPartitionShadowFactRow(t, ctx, db, "scope-e2e", "gen-e2e", "000-e2e-behind-01", "package_registry.package", "")
		insertPartitionShadowFactRow(t, ctx, db, "scope-e2e", "gen-e2e", "zzz-e2e-ahead-00", "incident.record", "")
		insertPartitionShadowFactRow(t, ctx, db, "scope-e2e", "gen-e2e", "zzz-e2e-ahead-01", "reducer_workload_identity", "")
		if _, err := db.ExecContext(ctx, `UPDATE fact_records SET payload = '{"e2e":"updated"}'::jsonb WHERE fact_id IN ('e2e-code-00', 'e2e-operations-03')`); err != nil {
			t.Fatalf("interleaved UPDATE: %v", err)
		}
		deleted := []string{"e2e-cloud_infra-01", "e2e-reducer_derived-02"}
		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE fact_id = $1 OR fact_id = $2`, deleted[0], deleted[1]); err != nil {
			t.Fatalf("interleaved DELETE: %v", err)
		}
		full := partitionbackfill.Config{BatchSize: 7, MaxBatches: 25, DeltaBatchSize: 5}
		var report partitionbackfill.Report
		for i := 0; i < 300; i++ {
			var err error
			report, err = partitionbackfill.RunPass(ctx, store, full)
			if err != nil {
				t.Fatalf("backfill pass %d: %v", i, err)
			}
			if report.Ready {
				break
			}
		}
		if !report.Ready {
			t.Fatal("backfill never reported Ready within 300 passes")
		}
		if ready, err := partitionbackfill.ShadowReady(ctx, store); err != nil || !ready {
			t.Fatalf("ShadowReady = %v, %v; want true, nil", ready, err)
		}
		var contractVersion string
		if err := db.QueryRowContext(ctx, `SELECT contract_version FROM fact_records_partition_backfill_markers WHERE marker_name = $1`, partitionbackfill.ReadyMarker).Scan(&contractVersion); err != nil {
			t.Fatalf("read ready marker: %v", err)
		}
		if contractVersion != "1" {
			t.Fatalf("marker contract_version = %q, want 1", contractVersion)
		}
		var phase, cursor string
		var indexesBuilt int
		if err := db.QueryRowContext(ctx, `SELECT phase, cursor_fact_id, indexes_built FROM fact_records_partition_backfill_progress WHERE marker_name = $1`, partitionbackfill.ReadyMarker).Scan(&phase, &cursor, &indexesBuilt); err != nil {
			t.Fatalf("read progress: %v", err)
		}
		if phase != "verify" || cursor != "" {
			t.Fatalf("progress = (%q, %q), want (verify, '')", phase, cursor)
		}

		verifyRoutedIndexCoverage(t, ctx, db, schema, "fact_records_partition_shadow", "fact_records_partition_shadow_", loadLiveSecondaryIndexes(t, ctx, db), schema, indexesBuilt)
		verifyPartitionShadowForeignKeys(t, ctx, db)

		cols := `fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, source_uri, source_record_id, observed_at, ingested_at, is_tombstone, payload, domain_family`
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM (SELECT `+cols+` FROM fact_records EXCEPT ALL SELECT `+cols+` FROM fact_records_partition_shadow) AS missing`); got != 0 {
			t.Fatalf("live-minus-shadow EXCEPT ALL = %d rows, want 0", got)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM (SELECT `+cols+` FROM fact_records_partition_shadow EXCEPT ALL SELECT `+cols+` FROM fact_records) AS extra`); got != 0 {
			t.Fatalf("shadow-minus-live EXCEPT ALL = %d rows, want 0", got)
		}
		for _, id := range deleted {
			if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_shadow WHERE fact_id = $1`, id); got != 0 {
				t.Fatalf("deleted row %q resurrected in shadow (%d rows)", id, got)
			}
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_delta`); got != 0 {
			t.Fatalf("%d delta rows remain after Ready, want 0", got)
		}
		again, err := partitionbackfill.RunPass(ctx, store, full)
		if err != nil {
			t.Fatalf("post-ready pass: %v", err)
		}
		if !again.AlreadyReady || !again.Ready {
			t.Fatalf("post-ready pass = %+v, want AlreadyReady", again)
		}
	})

	t.Run("phase 2 survives parent delete", func(t *testing.T) {
		// Wave 25B P0 #2: deleting a scope_generations row mid-backfill
		// cascades live fact_records deletes (logging 'D' deltas) and
		// orphans already-copied shadow rows. The backfill must add both
		// FKs NOT VALID, drain the delete deltas, and only then VALIDATE,
		// converging to Ready with both FKs convalidated instead of
		// wedging on 23503.
		ctx, db, _ := openPartitionShadowLiveDB(t)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-p0d2", "gen-p0d2")
		for _, family := range partitionShadowFamilies {
			kind := partitionShadowSeedKinds[family]
			for i := 0; i < 2; i++ {
				insertPartitionShadowFactRow(t, ctx, db, "scope-p0d2", "gen-p0d2", fmt.Sprintf("p0d2-%s-%02d", family, i), kind, "")
			}
		}
		store := postgres.SQLDB{DB: db}
		cfg := partitionbackfill.Config{BatchSize: 5, MaxBatches: 5, DeltaBatchSize: 5}
		phase := ""
		for i := 0; i < 50; i++ {
			report, err := partitionbackfill.RunPass(ctx, store, cfg)
			if err != nil {
				t.Fatalf("pre-delete pass %d: %v", i, err)
			}
			phase = report.Phase
			if phase == "indexes" {
				break
			}
		}
		if phase != "indexes" {
			t.Fatalf("backfill never reached indexes within 50 passes (phase %q)", phase)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM scope_generations WHERE generation_id = 'gen-p0d2'`); err != nil {
			t.Fatalf("delete parent generation: %v", err)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_delta WHERE op = 'D'`); got != 16 {
			t.Fatalf("delete deltas after generation delete = %d, want 16 (one per cascaded fact)", got)
		}
		var report partitionbackfill.Report
		for i := 0; i < 500; i++ {
			var err error
			report, err = partitionbackfill.RunPass(ctx, store, cfg)
			if err != nil {
				t.Fatalf("post-delete pass %d: %v (want convergence, never a 23503 wedge)", i, err)
			}
			if report.Ready {
				break
			}
		}
		if !report.Ready {
			t.Fatal("backfill never reported Ready within 500 passes after the parent delete")
		}
		if ready, err := partitionbackfill.ShadowReady(ctx, store); err != nil || !ready {
			t.Fatalf("ShadowReady = %v, %v; want true, nil", ready, err)
		}
		verifyPartitionShadowForeignKeys(t, ctx, db)
		cols := `fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, source_uri, source_record_id, observed_at, ingested_at, is_tombstone, payload, domain_family`
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM (SELECT `+cols+` FROM fact_records_partition_shadow EXCEPT ALL SELECT `+cols+` FROM fact_records) AS extra`); got != 0 {
			t.Fatalf("shadow-minus-live EXCEPT ALL = %d rows, want 0 (no orphan survives)", got)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_delta`); got != 0 {
			t.Fatalf("%d delta rows remain after Ready, want 0", got)
		}
	})

	t.Run("delta drain deletes exact seqs", func(t *testing.T) {
		// Wave 25B P0 #3: under READ COMMITTED with out-of-order BIGSERIAL
		// commits, DELETE ... WHERE seq <= max would eat a delta row that
		// committed after the drain's SELECT without replaying it. The
		// drain must delete exactly the seqs it replayed. Lock-stepped for
		// determinism: Tx A holds an uncommitted insert (seq 1), Tx C pins
		// the shadow parent EXCLUSIVE so the drain's replay blocks after
		// its SELECT, Tx A commits while the drain is blocked, then Tx C
		// releases and the drain's DELETE runs against a visible seq 1.
		ctx, db, _ := openPartitionShadowLiveDB(t)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-p0d3", "gen-p0d3")
		if _, err := db.ExecContext(ctx, `INSERT INTO fact_records_partition_backfill_progress (marker_name, phase) VALUES ($1, 'delta_drain')`, partitionbackfill.ReadyMarker); err != nil {
			t.Fatalf("preset progress to delta_drain: %v", err)
		}
		connA, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open Tx A conn: %v", err)
		}
		defer func() { _ = connA.Close() }()
		txA, err := connA.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin Tx A: %v", err)
		}
		now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
		if _, err := txA.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('p0d3-fact-a', 'scope-p0d3', 'gen-p0d3', 'file', 'code', 'p0d3-fact-a', 'git', 'p0d3-fact-a', $1, $1, FALSE, '{}'::jsonb)`, now); err != nil {
			t.Fatalf("Tx A uncommitted insert: %v", err)
		}
		insertPartitionShadowFactRow(t, ctx, db, "scope-p0d3", "gen-p0d3", "p0d3-fact-b", "file", "")
		connC, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open Tx C conn: %v", err)
		}
		defer func() { _ = connC.Close() }()
		txC, err := connC.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin Tx C: %v", err)
		}
		if _, err := txC.ExecContext(ctx, `LOCK TABLE fact_records_partition_shadow IN EXCLUSIVE MODE`); err != nil {
			t.Fatalf("Tx C shadow lock: %v", err)
		}
		type passOutcome struct {
			report partitionbackfill.Report
			err    error
		}
		done := make(chan passOutcome, 1)
		go func() {
			report, err := partitionbackfill.RunPass(ctx, postgres.SQLDB{DB: db}, partitionbackfill.Config{BatchSize: 100, MaxBatches: 1, DeltaBatchSize: 100})
			done <- passOutcome{report: report, err: err}
		}()
		blocked := false
		for i := 0; i < 750; i++ {
			var waiting int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_locks WHERE relation = 'fact_records_partition_shadow'::regclass AND NOT granted`).Scan(&waiting); err != nil {
				t.Fatalf("poll blocked drain: %v", err)
			}
			if waiting > 0 {
				blocked = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !blocked {
			t.Fatal("drain never blocked on the shadow lock within 15s (its SELECT may not have run)")
		}
		if err := txA.Commit(); err != nil {
			t.Fatalf("commit Tx A while drain blocked: %v", err)
		}
		if err := txC.Rollback(); err != nil {
			t.Fatalf("release Tx C shadow lock: %v", err)
		}
		outcome := <-done
		if outcome.err != nil {
			t.Fatalf("interleaved drain pass: %v", outcome.err)
		}
		if outcome.report.DeltasReplayed != 1 {
			t.Fatalf("interleaved drain replayed %d deltas, want 1 (only committed seq 2)", outcome.report.DeltasReplayed)
		}
		seqs := queryPartitionStrings(t, ctx, db, `SELECT seq::text FROM fact_records_partition_delta ORDER BY seq ASC`)
		if strings.Join(seqs, ",") != "1" {
			t.Fatalf("surviving delta seqs = %v, want [1] (seq 1 committed after the SELECT must survive the DELETE)", seqs)
		}
		second, err := partitionbackfill.RunPass(ctx, postgres.SQLDB{DB: db}, partitionbackfill.Config{BatchSize: 100, MaxBatches: 1, DeltaBatchSize: 100})
		if err != nil {
			t.Fatalf("follow-up drain pass: %v", err)
		}
		if second.DeltasReplayed != 1 {
			t.Fatalf("follow-up drain replayed %d deltas, want 1 (seq 1)", second.DeltasReplayed)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_shadow WHERE fact_id IN ('p0d3-fact-a', 'p0d3-fact-b')`); got != 2 {
			t.Fatalf("shadow holds %d of fact-A/fact-B, want 2", got)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_delta`); got != 0 {
			t.Fatalf("%d delta rows remain, want 0", got)
		}
	})

	t.Run("verify catches tail orphans", func(t *testing.T) {
		// Wave 25B P1 #4: the sweep finish must never stamp ready while
		// shadow rows past the sweep cursor exist. First with live rows
		// plus one tail orphan past MAX(live.fact_id), then with an empty
		// live table and a non-empty shadow: both must delete the orphan,
		// route back to delta_drain for a full re-sweep, and refuse ready.
		ctx, db, _ := openPartitionShadowLiveDB(t)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-p1d4", "gen-p1d4")
		insertPartitionShadowFactRow(t, ctx, db, "scope-p1d4", "gen-p1d4", "a-row-1", "file", "")
		insertPartitionShadowFactRow(t, ctx, db, "scope-p1d4", "gen-p1d4", "a-row-2", "file", "")
		if _, err := db.ExecContext(ctx, `INSERT INTO fact_records_partition_backfill_progress (marker_name, phase) VALUES ($1, 'verify')`, partitionbackfill.ReadyMarker); err != nil {
			t.Fatalf("preset progress to verify: %v", err)
		}
		// The shortcut skips Phase 2, so add its two outbound FKs NOT
		// VALID by hand: the drive passes through validate_fks, which
		// fails closed on a missing FK.
		for _, fk := range []string{
			`ALTER TABLE fact_records_partition_shadow ADD CONSTRAINT fact_records_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES ingestion_scopes (scope_id) ON DELETE CASCADE NOT VALID`,
			`ALTER TABLE fact_records_partition_shadow ADD CONSTRAINT fact_records_generation_id_fkey FOREIGN KEY (generation_id) REFERENCES scope_generations (generation_id) ON DELETE CASCADE NOT VALID`,
		} {
			if _, err := db.ExecContext(ctx, fk); err != nil {
				t.Fatalf("preset shadow FK: %v", err)
			}
		}
		now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
		insertShadowOrphan := func(factID string) {
			t.Helper()
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records_partition_shadow (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, 'scope-p1d4', 'gen-p1d4', 'file', 'code', $1, 'git', $1, $2, $2, FALSE, '{}'::jsonb)`, factID, now); err != nil {
				t.Fatalf("insert shadow orphan %q: %v", factID, err)
			}
		}
		store := postgres.SQLDB{DB: db}
		cfg := partitionbackfill.Config{BatchSize: 100, MaxBatches: 1, DeltaBatchSize: 100}
		// Drive one work unit per pass until the orphan is gone: the
		// finish unit that deletes it routes to delta_drain, and stopping
		// there keeps the shortcut (which skips Phase 2, so no FKs exist)
		// out of validate_fks. Ready at any point is a false stamp.
		driveUntilOrphanGone := func(orphan, what string) partitionbackfill.Report {
			t.Helper()
			var report partitionbackfill.Report
			for i := 0; i < 30; i++ {
				var err error
				report, err = partitionbackfill.RunPass(ctx, store, cfg)
				if err != nil {
					t.Fatalf("%s pass %d: %v", what, i, err)
				}
				if report.Ready {
					t.Fatalf("verify stamped ready with %s, want refusal", what)
				}
				if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_shadow WHERE fact_id = $1`, orphan); got == 0 {
					return report
				}
			}
			t.Fatalf("orphan %q survives 30 passes, want deleted by the sweep finish", orphan)
			return report
		}
		insertShadowOrphan("zzz-tail-orphan")
		if report := driveUntilOrphanGone("zzz-tail-orphan", "a tail orphan past MAX(live.fact_id)"); report.Phase != "delta_drain" {
			t.Fatalf("tail-orphan pass phase = %q, want delta_drain (cleanup plus full re-sweep)", report.Phase)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records`); err != nil {
			t.Fatalf("empty live fact_records: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records_partition_shadow`); err != nil {
			t.Fatalf("empty shadow: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM fact_records_partition_delta`); err != nil {
			t.Fatalf("empty deltas: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE fact_records_partition_backfill_progress SET phase = 'verify', cursor_fact_id = '' WHERE marker_name = $1`, partitionbackfill.ReadyMarker); err != nil {
			t.Fatalf("reset progress to verify: %v", err)
		}
		insertShadowOrphan("only-shadow-row")
		if report := driveUntilOrphanGone("only-shadow-row", "an empty live table and a non-empty shadow"); report.Phase != "delta_drain" {
			t.Fatalf("empty-live pass phase = %q, want delta_drain (cleanup plus full re-sweep)", report.Phase)
		}
		if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_shadow`); got != 0 {
			t.Fatalf("shadow holds %d rows with empty live, want 0 (orphan cleaned)", got)
		}
	})

	t.Run("public stage branch", func(t *testing.T) {
		// Wave 25B P2 #11: isolated schemas cannot host public, so the
		// eshu_partition_stage branch is proven on a disposable database
		// (template0, dropped afterwards) behind the standard opt-in.
		dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("set ESHU_POSTGRES_DSN to run the public-schema stage proof")
		}
		optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
		if optIn != "1" {
			t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the public-schema stage proof on a disposable PostgreSQL database")
		}
		admin, err := postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("derive postgres administrative DSN: %v", err)
		}
		ctx, pdb := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
			applyPartitionBackfillBootstrapPreCutover(t, ctx, database)
			return nil
		})
		var schema string
		if err := pdb.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			t.Fatalf("read disposable schema: %v", err)
		}
		if schema != "public" {
			t.Fatalf("disposable current_schema() = %q, want public", schema)
		}
		var parentRelkind string
		if err := pdb.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'eshu_partition_stage.fact_records'::regclass`).Scan(&parentRelkind); err != nil {
			t.Fatalf("probe stage parent: %v", err)
		}
		if parentRelkind != "p" {
			t.Fatalf("stage parent relkind = %q, want 'p'", parentRelkind)
		}
		leaves := queryPartitionStrings(t, ctx, pdb, `
SELECT c.relname
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_namespace n ON n.oid = p.relnamespace
WHERE p.relname = 'fact_records' AND n.nspname = 'eshu_partition_stage'
ORDER BY c.relname`)
		wantLeaves := make([]string, 0, 8)
		for _, family := range partitionShadowFamilies {
			wantLeaves = append(wantLeaves, "fact_records_"+family)
		}
		sort.Strings(wantLeaves)
		if strings.Join(leaves, ",") != strings.Join(wantLeaves, ",") {
			t.Fatalf("stage leaves = %v, want %v", leaves, wantLeaves)
		}
		if got := queryPartitionInt(t, ctx, pdb, `
SELECT COUNT(*)
FROM pg_class c
JOIN pg_inherits i ON i.inhrelid = c.oid
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_namespace n ON n.oid = p.relnamespace
WHERE p.relname = 'fact_records' AND n.nspname = 'eshu_partition_stage'
  AND 'autovacuum_vacuum_scale_factor=0.02' = ANY (c.reloptions)
  AND 'autovacuum_vacuum_insert_scale_factor=0.05' = ANY (c.reloptions)`); got != 8 {
			t.Fatalf("%d stage leaves carry 279 autovacuum reloptions, want 8", got)
		}
		unique := queryPartitionStrings(t, ctx, pdb, `
SELECT c.relname || ' ' || pg_get_constraintdef(o.oid)
FROM pg_constraint o
JOIN pg_class c ON c.oid = o.conindid
WHERE o.conrelid = 'eshu_partition_stage.fact_records'::regclass
  AND o.contype IN ('p', 'u')`)
		if len(unique) != 1 || !strings.Contains(unique[0], "PRIMARY KEY (domain_family, fact_id)") {
			t.Fatalf("stage unique constraints = %v, want sole PRIMARY KEY (domain_family, fact_id)", unique)
		}
		liveCols := queryPartitionStrings(t, ctx, pdb, `
SELECT attname || ':' || attnotnull::text || ':' || pg_catalog.format_type(atttypid, atttypmod)
FROM pg_attribute WHERE attrelid = 'public.fact_records'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
		stageCols := queryPartitionStrings(t, ctx, pdb, `
SELECT attname || ':' || attnotnull::text || ':' || pg_catalog.format_type(atttypid, atttypmod)
FROM pg_attribute WHERE attrelid = 'eshu_partition_stage.fact_records'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
		if strings.Join(liveCols, ",") != strings.Join(stageCols, ",") {
			t.Fatalf("stage columns differ from live:\nlive:   %v\nstage: %v", liveCols, stageCols)
		}
		liveDefs := queryPartitionAttrDefs(t, ctx, pdb, "public.fact_records")
		stageDefs := queryPartitionAttrDefs(t, ctx, pdb, "eshu_partition_stage.fact_records")
		if strings.Join(liveDefs, ",") != strings.Join(stageDefs, ",") {
			t.Fatalf("stage column defaults differ from live:\nlive:   %v\nstage: %v", liveDefs, stageDefs)
		}
		if got := queryPartitionInt(t, ctx, pdb, `
SELECT COUNT(*) FROM pg_trigger
WHERE tgrelid = 'public.fact_records'::regclass AND NOT tgisinternal
  AND tgname = 'fact_records_partition_delta_capture_trg'`); got != 1 {
			t.Fatalf("delta capture triggers on public.fact_records = %d, want 1", got)
		}
		var prosrc string
		if err := pdb.QueryRowContext(ctx, `
SELECT prosrc FROM pg_proc
WHERE proname = 'fact_records_capture_partition_delta'
  AND pronamespace = 'public'::regnamespace`).Scan(&prosrc); err != nil {
			t.Fatalf("read public capture function body: %v", err)
		}
		if strings.Contains(prosrc, "TG_TABLE_SCHEMA") || strings.Contains(prosrc, "EXECUTE") {
			t.Fatalf("public capture function body still routes dynamically:\n%s", prosrc)
		}
		if !strings.Contains(strings.ReplaceAll(prosrc, `"`, ""), "public.fact_records_partition_delta") {
			t.Fatalf("public capture function body lacks the static public qualifier:\n%s", prosrc)
		}
		var publicExecute bool
		if err := pdb.QueryRowContext(ctx, `SELECT has_function_privilege('public', 'public.fact_records_capture_partition_delta()', 'EXECUTE')`).Scan(&publicExecute); err != nil {
			t.Fatalf("probe PUBLIC execute: %v", err)
		}
		if publicExecute {
			t.Fatal("PUBLIC can EXECUTE the public capture function, want revoked")
		}
		applyPartitionBackfillBootstrapPreCutover(t, ctx, pdb)
		if got := queryPartitionInt(t, ctx, pdb, `
SELECT COUNT(*) FROM pg_trigger
WHERE tgrelid = 'public.fact_records'::regclass AND NOT tgisinternal
  AND tgname = 'fact_records_partition_delta_capture_trg'`); got != 1 {
			t.Fatalf("delta capture triggers after re-apply = %d, want 1", got)
		}
		seedPartitionShadowScopeGen(t, ctx, pdb, "scope-pub", "gen-pub")
		for i := 0; i < 3; i++ {
			insertPartitionShadowFactRow(t, ctx, pdb, "scope-pub", "gen-pub", fmt.Sprintf("pub-%02d", i), "file", "")
		}
		report, err := partitionbackfill.RunPass(ctx, postgres.SQLDB{DB: pdb}, partitionbackfill.Config{BatchSize: 100, MaxBatches: 1, DeltaBatchSize: 100})
		if err != nil {
			t.Fatalf("public copy pass: %v", err)
		}
		if report.RowsCopied != 3 {
			t.Fatalf("public copy pass copied %d rows, want 3", report.RowsCopied)
		}
		if got := queryPartitionInt(t, ctx, pdb, `SELECT COUNT(*) FROM eshu_partition_stage.fact_records`); got != 3 {
			t.Fatalf("stage parent holds %d rows, want 3", got)
		}
	})

	t.Run("no leaked roles", func(t *testing.T) {
		// Wave 25B P3 #14: every role this run created above must be gone
		// from pg_roles (this subtest runs last; subtests are sequential
		// so every earlier cleanup has run).
		if len(createdRoles) == 0 {
			t.Skip("no proof roles were created in this filtered run, nothing to check")
		}
		for _, role := range createdRoles {
			if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM pg_roles WHERE rolname = $1`, role); got != 0 {
				t.Fatalf("role %q still present in pg_roles, want dropped with zero leak", role)
			}
		}
	})
}

func quoteLiveIdent(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

var (
	liveIndexDefHeadPattern = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+(\S+)\s+ON\s+(\S+)\s+(.*)$`)
	liveKindLiteralPattern  = regexp.MustCompile(`'((?:[^']|'')+)'::text`)
	liveReducerNotLike      = regexp.MustCompile(`(?is)\bfact_kind\s*(?:NOT\s+LIKE|!~~)\s*'reducer\\_%'`)
)

func normalizeLiveIndexDef(def, schema string) string {
	def = strings.ReplaceAll(def, "IF NOT EXISTS ", "")
	// pg_get_indexdef renders partitioned indexes with ON ONLY.
	def = strings.ReplaceAll(def, " ON ONLY ", " ON ")
	def = liveIndexDefHeadPattern.ReplaceAllString(def, "CREATE INDEX N ON T $3")
	def = strings.ReplaceAll(def, schema+".", "")
	def = strings.ReplaceAll(def, `"`, "")
	return strings.Join(strings.Fields(def), " ")
}

// liveShadowIndexRow is one catalog index with its normalized definition.
type liveShadowIndexRow struct {
	name       string
	definition string
	reloptions string
}

// loadLiveSecondaryIndexes discovers live fact_records secondary indexes
// independently of the backfill implementation.
func loadLiveSecondaryIndexes(t *testing.T, ctx context.Context, db *sql.DB) []liveShadowIndexRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT c.relname, pg_get_indexdef(i.indexrelid), COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class t ON t.oid = i.indrelid
WHERE t.relname = 'fact_records'
  AND t.relnamespace = current_schema()::regnamespace
  AND NOT i.indisprimary
ORDER BY c.relname ASC`)
	if err != nil {
		t.Fatalf("discover live secondary indexes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var indexes []liveShadowIndexRow
	for rows.Next() {
		var row liveShadowIndexRow
		if err := rows.Scan(&row.name, &row.definition, &row.reloptions); err != nil {
			t.Fatalf("scan live secondary indexes: %v", err)
		}
		indexes = append(indexes, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate live secondary indexes: %v", err)
	}
	return indexes
}

// routeLiveShadowIndex maps one live index to its expected shadow targets
// with a deliberately simple reading: every '...'::text literal that is a
// registered fact_kind votes its family (payload-key literals are not
// kinds, so they never vote). The production classifier parses
// fact_kind-comparison positions instead; both readings agree on the live
// set, so a skew between them fails loudly here.
func routeLiveShadowIndex(t *testing.T, kinds map[string]facts.DomainFamily, name, def string) (parent bool, families []string) {
	t.Helper()
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(def)), "CREATE UNIQUE INDEX") {
		t.Fatalf("live index %q is unique: no shadow rebuild can preserve it", name)
	}
	if liveReducerNotLike.MatchString(def) {
		leaves := make([]string, 0, 7)
		for _, family := range partitionShadowFamilies {
			if family != "reducer_derived" {
				leaves = append(leaves, family)
			}
		}
		return false, leaves
	}
	votes := map[string]bool{}
	for _, match := range liveKindLiteralPattern.FindAllStringSubmatch(def, -1) {
		literal := strings.ReplaceAll(match[1], "''", "'")
		if family, ok := kinds[literal]; ok {
			votes[string(family)] = true
		}
	}
	if len(votes) == 0 {
		switch name {
		case "fact_records_scope_generation_idx",
			"fact_records_collector_status_active_idx",
			"fact_records_scope_generation_keyset_idx":
			return true, nil
		default:
			t.Fatalf("live index %q carries no fact_kind literal and is not a known global", name)
		}
	}
	for _, family := range partitionShadowFamilies {
		if votes[family] {
			families = append(families, family)
		}
	}
	if len(families) == len(partitionShadowFamilies) {
		return true, nil
	}
	return false, families
}

// verifyRoutedIndexCoverage proves every pre-cutover live secondary index
// was rebuilt on exactly its owning routed target(s): parent-attached
// globals live on parent (with one auto partition child per leaf),
// leaf-local indexes live on exactly their owning leafPrefix leaves and
// nowhere else, and fastupdate=off survived on both trigram leaves. Both
// the shadow backfill proof (parent fact_records_partition_shadow) and the
// 522 cutover proof (parent fact_records) judge against this one oracle. A
// negative wantProgress skips the backfill progress-row pin (cutover
// schemas never ran the backfill progress writer against this parent).
func verifyRoutedIndexCoverage(t *testing.T, ctx context.Context, db *sql.DB, schema, parent, leafPrefix string, live []liveShadowIndexRow, liveSchema string, wantProgress int) {
	t.Helper()
	kinds := facts.AllFactKindDomainFamilies()
	if len(live) == 0 {
		t.Fatal("no live secondary indexes discovered")
	}

	shadowParentDefs := map[string]int{}
	shadowParentOIDs := map[string]uint32{}
	rows, err := db.QueryContext(ctx, `
SELECT c.oid, pg_get_indexdef(i.indexrelid)
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class t ON t.oid = i.indrelid
WHERE t.relname = $1
  AND t.relnamespace = current_schema()::regnamespace
  AND NOT i.indisprimary`, parent)
	if err != nil {
		t.Fatalf("discover shadow parent indexes: %v", err)
	}
	for rows.Next() {
		var oid uint32
		var def string
		if err := rows.Scan(&oid, &def); err != nil {
			t.Fatalf("scan shadow parent indexes: %v", err)
		}
		normalized := normalizeLiveIndexDef(def, schema)
		shadowParentDefs[normalized]++
		shadowParentOIDs[normalized] = oid
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate shadow parent indexes: %v", err)
	}

	leafDefs := map[string]map[string]int{}
	trgmLeaves := map[string]bool{}
	for _, family := range partitionShadowFamilies {
		leaf := leafPrefix + family
		leafRows, err := db.QueryContext(ctx, `
SELECT pg_get_indexdef(i.indexrelid), COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class t ON t.oid = i.indrelid
WHERE t.relname = $1
  AND t.relnamespace = current_schema()::regnamespace
  AND NOT c.relispartition
  AND NOT i.indisprimary`, leaf)
		if err != nil {
			t.Fatalf("discover leaf %q indexes: %v", leaf, err)
		}
		defs := map[string]int{}
		for leafRows.Next() {
			var def, opts string
			if err := leafRows.Scan(&def, &opts); err != nil {
				t.Fatalf("scan leaf %q indexes: %v", leaf, err)
			}
			normalized := normalizeLiveIndexDef(def, schema)
			defs[normalized]++
			if strings.Contains(normalized, "gin_trgm_ops") {
				if !strings.Contains(opts, "fastupdate=off") {
					t.Fatalf("leaf %q trigram index lost fastupdate=off (reloptions %q)", leaf, opts)
				}
				trgmLeaves[family] = true
			}
		}
		_ = leafRows.Close()
		if err := leafRows.Err(); err != nil {
			t.Fatalf("iterate leaf %q indexes: %v", leaf, err)
		}
		leafDefs[family] = defs
	}

	plannedBuilds := 0
	for _, index := range live {
		parent, families := routeLiveShadowIndex(t, kinds, index.name, index.definition)
		// Live definitions normalize against their own schema: the
		// cutover proof loads them from a reference heap whose schema
		// differs from the partitioned database under test.
		normalized := normalizeLiveIndexDef(index.definition, liveSchema)
		if parent {
			plannedBuilds++
			if shadowParentDefs[normalized] != 1 {
				t.Fatalf("global %q parent-attached builds = %d, want 1", index.name, shadowParentDefs[normalized])
			}
			for _, family := range partitionShadowFamilies {
				if leafDefs[family][normalized] != 0 {
					t.Fatalf("global %q also built leaf-local on %q", index.name, family)
				}
			}
			var children int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_inherits WHERE inhparent = $1`, shadowParentOIDs[normalized]).Scan(&children); err != nil {
				t.Fatalf("count auto children of %q: %v", index.name, err)
			}
			if children != 8 {
				t.Fatalf("global %q has %d auto partition children, want 8", index.name, children)
			}
			continue
		}
		plannedBuilds += len(families)
		want := map[string]bool{}
		for _, family := range families {
			want[family] = true
		}
		for _, family := range partitionShadowFamilies {
			got := leafDefs[family][normalized]
			if want[family] {
				if got != 1 {
					t.Fatalf("index %q leaf-local builds on %q = %d, want 1", index.name, family, got)
				}
				continue
			}
			if got != 0 {
				t.Fatalf("index %q built on non-owning leaf %q", index.name, family)
			}
		}
		if shadowParentDefs[normalized] != 0 {
			t.Fatalf("leaf-local index %q also built parent-attached", index.name)
		}
	}

	actualLeafLocal := 0
	for _, defs := range leafDefs {
		for _, count := range defs {
			actualLeafLocal += count
		}
	}
	actualParentAttached := 0
	for _, count := range shadowParentDefs {
		actualParentAttached += count
	}
	t.Logf("routed coverage on %s: %d live secondary indexes -> %d leaf-local + %d parent-attached builds", parent, len(live), actualLeafLocal, actualParentAttached)
	if actualLeafLocal+actualParentAttached != plannedBuilds {
		t.Fatalf("routed builds = %d leaf-local + %d parent-attached, want %d planned", actualLeafLocal, actualParentAttached, plannedBuilds)
	}
	if wantProgress >= 0 && wantProgress != plannedBuilds+2 {
		t.Fatalf("progress indexes_built = %d, want %d (%d builds + 2 FK adds)", wantProgress, plannedBuilds+2, plannedBuilds)
	}
	if len(trgmLeaves) != 2 || !trgmLeaves["code"] || !trgmLeaves["cloud_infra"] {
		t.Fatalf("trigram fastupdate=off leaves = %v, want [cloud_infra code]", trgmLeaves)
	}
}

// verifyPartitionShadowForeignKeys proves both outbound FKs exist on the
// shadow parent, validated, cascading, and referencing the live parents.
func verifyPartitionShadowForeignKeys(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, want := range []struct {
		name      string
		column    string
		reference string
	}{
		{"fact_records_scope_id_fkey", "scope_id", "ingestion_scopes"},
		{"fact_records_generation_id_fkey", "generation_id", "scope_generations"},
	} {
		var (
			validated  bool
			deltype    string
			localCols  string
			refTable   string
			refColumns string
		)
		if err := db.QueryRowContext(ctx, `
SELECT o.convalidated, o.confdeltype::text,
       (SELECT string_agg(a.attname, ',' ORDER BY u.ord)
        FROM unnest(o.conkey) WITH ORDINALITY AS u(attnum, ord)
        JOIN pg_attribute a ON a.attrelid = o.conrelid AND a.attnum = u.attnum),
       c.relname,
       (SELECT string_agg(a.attname, ',' ORDER BY u.ord)
        FROM unnest(o.confkey) WITH ORDINALITY AS u(attnum, ord)
        JOIN pg_attribute a ON a.attrelid = o.confrelid AND a.attnum = u.attnum)
FROM pg_constraint o
JOIN pg_class c ON c.oid = o.confrelid
WHERE o.conrelid = 'fact_records_partition_shadow'::regclass
  AND o.conname = $1
  AND o.contype = 'f'`, want.name).Scan(&validated, &deltype, &localCols, &refTable, &refColumns); err != nil {
			t.Fatalf("probe shadow FK %q: %v", want.name, err)
		}
		if !validated {
			t.Fatalf("shadow FK %q convalidated = false, want true", want.name)
		}
		if deltype != "c" {
			t.Fatalf("shadow FK %q confdeltype = %q, want cascade", want.name, deltype)
		}
		if refTable != want.reference {
			t.Fatalf("shadow FK %q references %q, want %q", want.name, refTable, want.reference)
		}
		if refColumns != want.column {
			t.Fatalf("shadow FK %q references column %q, want %q", want.name, refColumns, want.column)
		}
		if localCols != want.column {
			t.Fatalf("shadow FK %q local column %q, want %q", want.name, localCols, want.column)
		}
	}
}
