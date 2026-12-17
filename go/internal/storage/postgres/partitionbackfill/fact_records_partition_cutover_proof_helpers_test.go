// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/partitionbackfill"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// openCutoverLiveDB opens one isolated schema bootstrapped by bootstrap,
// which is either applyCutoverFullBootstrap (fresh path through 522) or
// applyPartitionBackfillBootstrapPreCutover (populated pre-cutover).
func openCutoverLiveDB(t *testing.T, prefix string, bootstrap func(*testing.T, context.Context, *sql.DB)) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 Stage 2B PR4b live PG18 cutover proof")
	}
	db := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		bootstrap(t, ctx, database)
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

// applyCutoverFullBootstrap replays every migration including the 522
// cutover, mirroring ApplyBootstrapWithoutContentSearchIndexes'
// public-only skip for isolated test schemas.
func applyCutoverFullBootstrap(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read bootstrap schema: %v", err)
	}
	kept := make([]postgres.Definition, 0, 512)
	sawCutover := false
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == "fact_records_partition_cutover" {
			sawCutover = true
		}
		if def.PublicOnly && schema != "public" {
			continue
		}
		kept = append(kept, def)
	}
	if !sawCutover {
		t.Fatal("migration 522 fact_records_partition_cutover missing from bootstrap definitions")
	}
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, kept); err != nil {
		t.Fatalf("apply full bootstrap through 522: %v", err)
	}
	assertCutoverRelkind(t, ctx, db, "p")
}

func assertCutoverRelkind(t *testing.T, ctx context.Context, db *sql.DB, want string) {
	t.Helper()
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("probe live fact_records relkind: %v", err)
	}
	if relkind != want {
		t.Fatalf("live fact_records relkind = %q, want %q", relkind, want)
	}
}

// applyCutoverMigrationAlone runs only the 522 DO block, returning its
// error so fail-closed proofs can assert on it.
func applyCutoverMigrationAlone(ctx context.Context, db *sql.DB) error {
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == "fact_records_partition_cutover" {
			return postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, []postgres.Definition{def})
		}
	}
	panic("migration fact_records_partition_cutover missing from bootstrap definitions")
}

// runCutoverBackfillToReady drives the online backfill until it stamps the
// ready marker, then proves the delta table drained to zero rows.
func runCutoverBackfillToReady(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	store := postgres.SQLDB{DB: db}
	full := partitionbackfill.Config{BatchSize: 25, MaxBatches: 25, DeltaBatchSize: 25}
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
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM fact_records_partition_delta`); got != 0 {
		t.Fatalf("%d delta rows remain after Ready, want 0", got)
	}
}

// seedCutoverViewRow plants the full join chain the legacy arm of
// container_image_identity_current_supports needs: an active generation, a
// scope_state row with active_set_id NULL, and one
// reducer_container_image_identity fact carrying a digest payload.
func seedCutoverViewRow(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, factID string) {
	t.Helper()
	seedPartitionShadowScopeGen(t, ctx, db, scopeID, genID)
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		t.Fatalf("activate scope generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO container_image_identity_scope_state (scope_id, active_generation_id, activation_epoch, active_set_id)
		VALUES ($1, $2, 1, NULL)
		ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id,
		  activation_epoch = EXCLUDED.activation_epoch, active_set_id = NULL`, scopeID, genID); err != nil {
		t.Fatalf("seed scope_state: %v", err)
	}
	insertPartitionShadowFactRow(t, ctx, db, scopeID, genID, factID, "reducer_container_image_identity",
		`{"digest":"sha256:cutover-proof","image_ref":"example.test/app:1","outcome":"supported"}`)
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM container_image_identity_current_supports WHERE scope_id = $1`, scopeID); got != 1 {
		t.Fatalf("view returns %d rows pre-cutover, want 1", got)
	}
}

// cutoverCatalogSnapshot renders the post-cutover catalog surface as
// canonical lines: partition shape, constraints, indexes (names only where
// 522 computes them deterministically; auto partition children render
// name-free), triggers, statistics, the rebound view, the refreshed
// function, and cloned grants. Isolated schema names differ per database,
// so every rendered definition is schema-stripped before comparison.
func cutoverCatalogSnapshot(t *testing.T, ctx context.Context, db *sql.DB, schema string) []string {
	t.Helper()
	strip := func(def string) string {
		def = strings.ReplaceAll(def, schema+".", "")
		def = strings.ReplaceAll(def, `"`, "")
		return strings.Join(strings.Fields(def), " ")
	}
	var lines []string
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("snapshot relkind: %v", err)
	}
	lines = append(lines, "relkind|"+relkind)
	for _, leaf := range queryPartitionStrings(t, ctx, db, `
SELECT c.relname || '|' || pg_get_expr(c.relpartbound, c.oid) || '|' || COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'fact_records' AND p.relnamespace = current_schema()::regnamespace
ORDER BY c.relname`) {
		lines = append(lines, "leaf|"+strip(leaf))
	}
	for _, constraint := range queryPartitionStrings(t, ctx, db, `
SELECT c.relname || ' ' || pg_get_constraintdef(o.oid)
FROM pg_constraint o
JOIN pg_class c ON c.oid = o.conindid
WHERE o.conrelid = 'fact_records'::regclass AND o.contype IN ('p', 'u')`) {
		lines = append(lines, "unique|"+strip(constraint))
	}
	for _, fk := range queryPartitionStrings(t, ctx, db, `
SELECT o.conname || '|' || o.convalidated::text || '|' || o.confdeltype::text || '|' ||
       (SELECT string_agg(a.attname, ',' ORDER BY u.ord) FROM unnest(o.conkey) WITH ORDINALITY AS u(attnum, ord)
        JOIN pg_attribute a ON a.attrelid = o.conrelid AND a.attnum = u.attnum) || '|' ||
       c.relname || '|' ||
       (SELECT string_agg(a.attname, ',' ORDER BY u.ord) FROM unnest(o.confkey) WITH ORDINALITY AS u(attnum, ord)
        JOIN pg_attribute a ON a.attrelid = o.confrelid AND a.attnum = u.attnum)
FROM pg_constraint o
JOIN pg_class c ON c.oid = o.confrelid
WHERE o.conrelid = 'fact_records'::regclass AND o.contype = 'f'
ORDER BY o.conname`) {
		lines = append(lines, "fk|"+strip(fk))
	}
	for _, idx := range queryPartitionStrings(t, ctx, db, `
SELECT pg_get_indexdef(i.indexrelid) || '|' || i.indisvalid::text || '|' || COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class tt ON tt.oid = i.indrelid
WHERE tt.relname = 'fact_records' AND tt.relnamespace = current_schema()::regnamespace
  AND NOT i.indisprimary`) {
		lines = append(lines, "pidx|"+strip(idx))
	}
	for _, family := range partitionShadowFamilies {
		leafRows, err := db.QueryContext(ctx, `
SELECT c.relname, c.relispartition, pg_get_indexdef(i.indexrelid), i.indisvalid, COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class tt ON tt.oid = i.indrelid
WHERE tt.relname = $1 AND tt.relnamespace = current_schema()::regnamespace
  AND NOT i.indisprimary`, "fact_records_"+family)
		if err != nil {
			t.Fatalf("snapshot leaf %q indexes: %v", family, err)
		}
		for leafRows.Next() {
			var name, def, opts string
			var isPartition, valid bool
			if err := leafRows.Scan(&name, &isPartition, &def, &valid, &opts); err != nil {
				t.Fatalf("scan leaf %q indexes: %v", family, err)
			}
			// Auto partition children render name-free: PostgreSQL derives
			// their names, so only the normalized definition compares.
			// Standalone leaf-local names are 522-computed on both paths,
			// so they compare exactly.
			rendered := name + "|" + strip(def)
			if isPartition {
				rendered = "AUTO|" + normalizeLiveIndexDef(def, schema)
			}
			lines = append(lines, fmt.Sprintf("lidx|%s|%s|%t|%s", family, rendered, valid, opts))
		}
		_ = leafRows.Close()
		if err := leafRows.Err(); err != nil {
			t.Fatalf("iterate leaf %q indexes: %v", family, err)
		}
	}
	for _, trg := range queryPartitionStrings(t, ctx, db, `
SELECT tgname || '|' || tgenabled::text || '|' || pg_get_triggerdef(oid)
FROM pg_trigger
WHERE tgrelid = 'fact_records'::regclass AND NOT tgisinternal
ORDER BY tgname`) {
		lines = append(lines, "trg|"+strip(trg))
	}
	for _, stat := range queryPartitionStrings(t, ctx, db, `
SELECT s.stxname || '|' || pg_get_statisticsobjdef(s.oid)
FROM pg_statistic_ext s
JOIN pg_statistic_ext_data d ON d.stxoid = s.oid
WHERE s.stxrelid = 'fact_records'::regclass
ORDER BY s.stxname`) {
		lines = append(lines, "stat|"+strip(stat))
	}
	var viewdef, viewopts string
	if err := db.QueryRowContext(ctx, `
SELECT pg_get_viewdef(c.oid), COALESCE(array_to_string(c.reloptions, ','), '')
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = 'container_image_identity_current_supports'
  AND n.nspname = current_schema()`).Scan(&viewdef, &viewopts); err != nil {
		t.Fatalf("snapshot view: %v", err)
	}
	lines = append(lines, "view|"+strip(viewdef)+"|"+strip(viewopts))
	// The authorize function exists only where migration 264 applied
	// (public bootstraps); isolated schemas record its absence, and the
	// public-branch proof covers the refresh behavior itself.
	funcdefs := queryPartitionStrings(t, ctx, db, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'eshu_security' AND p.proname = 'authorize_static_impact_public_v1'`)
	if len(funcdefs) == 0 {
		lines = append(lines, "func|<absent>")
	} else {
		lines = append(lines, "func|"+strings.Join(strings.Fields(funcdefs[0]), " "))
	}
	var relacl sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT relacl::text FROM pg_class WHERE oid = 'fact_records'::regclass`).Scan(&relacl); err != nil {
		t.Fatalf("snapshot relacl: %v", err)
	}
	lines = append(lines, "relacl|"+relacl.String)
	for _, attacl := range queryPartitionStrings(t, ctx, db, `
SELECT attname || '|' || COALESCE(attacl::text, '')
FROM pg_attribute WHERE attrelid = 'fact_records'::regclass AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`) {
		lines = append(lines, "attacl|"+attacl)
	}
	sort.Strings(lines)
	return lines
}

// assertCutoverSnapshotsEqual diffs two catalog snapshots line by line,
// failing with the first diverging lines instead of a wall of text.
func assertCutoverSnapshotsEqual(t *testing.T, a, b []string) {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("snapshot line counts differ: fresh=%d populated=%d", len(a), len(b))
	}
	var diffs []string
	for i := range a {
		if a[i] != b[i] {
			diffs = append(diffs, fmt.Sprintf("line %d:\n  fresh:    %s\n  populated: %s", i, a[i], b[i]))
			if len(diffs) >= 10 {
				break
			}
		}
	}
	if len(diffs) > 0 {
		t.Fatalf("catalog parity mismatch (%d lines compared):\n%s", len(a), strings.Join(diffs, "\n"))
	}
	t.Logf("catalog parity: %d lines identical", len(a))
}

// cutoverRowFingerprint hashes every fact_records row in stable order plus
// per-family counts, so the populated path proves the swap preserved rows.
func cutoverRowFingerprint(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	counts := queryPartitionStrings(t, ctx, db, `SELECT domain_family || '=' || COUNT(*) FROM fact_records GROUP BY domain_family ORDER BY domain_family`)
	var digest string
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(md5(string_agg(fact_id || chr(31) || payload::text || chr(31) || domain_family, chr(30) ORDER BY fact_id)), 'empty') FROM fact_records`).Scan(&digest); err != nil {
		t.Fatalf("fingerprint rows: %v", err)
	}
	return digest + "|" + strings.Join(counts, ",")
}

// grantCutoverProofRole creates one NOLOGIN role and applies the identical
// table-level plus column-level grants both databases compare: table
// SELECT/INSERT with UPDATE scoped to the payload column only.
func grantCutoverProofRole(t *testing.T, ctx context.Context, db *sql.DB, schema, role string) {
	t.Helper()
	for _, stmt := range []string{
		`GRANT USAGE ON SCHEMA ` + quoteLiveIdent(schema) + ` TO ` + quoteLiveIdent(role),
		`GRANT SELECT, INSERT ON fact_records TO ` + quoteLiveIdent(role),
		`GRANT UPDATE (payload) ON fact_records TO ` + quoteLiveIdent(role),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("grant %q: %v", stmt, err)
		}
	}
}

// dropCutoverProofRole revokes the proof role's grants in both compared
// schemas before dropping it once: the role is database-global, so two
// single-schema drops would race the second revoke against a missing role.
func dropCutoverProofRole(t *testing.T, dbA *sql.DB, schemaA string, dbB *sql.DB, schemaB, role string) {
	t.Helper()
	ctx := context.Background()
	revoke := func(db *sql.DB, schema string) {
		for _, stmt := range []string{
			`REVOKE ALL ON SCHEMA ` + quoteLiveIdent(schema) + ` FROM ` + quoteLiveIdent(role),
			`REVOKE ALL ON ALL TABLES IN SCHEMA ` + quoteLiveIdent(schema) + ` FROM ` + quoteLiveIdent(role),
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("role cleanup %q: %v", stmt, err)
			}
		}
	}
	revoke(dbA, schemaA)
	revoke(dbB, schemaB)
	for _, stmt := range []string{
		`DROP OWNED BY ` + quoteLiveIdent(role),
		`DROP ROLE IF EXISTS ` + quoteLiveIdent(role),
	} {
		if _, err := dbB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("role cleanup %q: %v", stmt, err)
		}
	}
}

// probeCutoverProofRole exercises the cloned grants through SET ROLE: reads
// and payload writes succeed, while a non-granted column write fails 42501.
func probeCutoverProofRole(t *testing.T, ctx context.Context, db *sql.DB, role, factID string) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open session conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `SET ROLE `+quoteLiveIdent(role)); err != nil {
		t.Fatalf("SET ROLE: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), `RESET ROLE`) }()
	var count int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records`).Scan(&count); err != nil {
		t.Fatalf("restricted SELECT: %v", err)
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1, 'scope-cutover', 'gen-cutover', 'file', 'code', $1, 'git', $1, $2, $2, FALSE, '{}'::jsonb)`, factID, now); err != nil {
		t.Fatalf("restricted INSERT (want zero 42501): %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE fact_records SET payload = '{"lp":true}'::jsonb WHERE fact_id = $1`, factID); err != nil {
		t.Fatalf("restricted column UPDATE (want zero 42501): %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE fact_records SET fact_kind = 'file' WHERE fact_id = $1`, factID); err == nil || !strings.Contains(err.Error(), "42501") {
		t.Fatalf("ungranted column UPDATE = %v, want 42501 denial", err)
	}
}

// pinCutoverCatalogCounts asserts the absolute pins snapshot equality
// alone cannot prove: 8 autovacuumed leaves, no DEFAULT, sole PK, two
// validated cascading FKs, 8 carried triggers, zero delta trigger, 6
// statistics objects, and the security_invoker view rebind.
func pinCutoverCatalogCounts(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	leafFrom := `FROM pg_class c JOIN pg_inherits i ON i.inhrelid = c.oid JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'fact_records' AND p.relnamespace = current_schema()::regnamespace`
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) `+leafFrom); got != 8 {
		t.Fatalf("cutover leaves = %d, want 8", got)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) `+leafFrom+`
  AND pg_get_expr(c.relpartbound, c.oid) ILIKE '%DEFAULT%'`); got != 0 {
		t.Fatalf("cutover DEFAULT partitions = %d, want 0", got)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) `+leafFrom+`
  AND 'autovacuum_vacuum_scale_factor=0.02' = ANY (c.reloptions)
  AND 'autovacuum_vacuum_insert_scale_factor=0.05' = ANY (c.reloptions)`); got != 8 {
		t.Fatalf("%d leaves carry 279 autovacuum reloptions, want 8", got)
	}
	unique := queryPartitionStrings(t, ctx, db, `SELECT c.relname || ' ' || pg_get_constraintdef(o.oid) FROM pg_constraint o
JOIN pg_class c ON c.oid = o.conindid WHERE o.conrelid = 'fact_records'::regclass AND o.contype IN ('p', 'u')`)
	if len(unique) != 1 || !strings.Contains(unique[0], "PRIMARY KEY (domain_family, fact_id)") {
		t.Fatalf("cutover unique constraints = %v, want sole PRIMARY KEY (domain_family, fact_id)", unique)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM pg_constraint
WHERE conrelid = 'fact_records'::regclass AND contype = 'f' AND convalidated AND confdeltype = 'c'`); got != 2 {
		t.Fatalf("validated cascading FKs = %d, want 2", got)
	}
	trgFrom := `FROM pg_trigger WHERE tgrelid = 'fact_records'::regclass`
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) `+trgFrom+` AND NOT tgisinternal`); got != 8 {
		t.Fatalf("carried row triggers = %d, want 8", got)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) `+trgFrom+` AND tgname = 'fact_records_partition_delta_capture_trg'`); got != 0 {
		t.Fatalf("delta capture triggers survive = %d, want 0", got)
	}
	if got := queryPartitionInt(t, ctx, db, `SELECT COUNT(*) FROM pg_statistic_ext WHERE stxrelid = 'fact_records'::regclass`); got != 6 {
		t.Fatalf("extended statistics objects on parent = %d, want 6", got)
	}
	if got := queryPartitionInt(t, ctx, db, `
SELECT COUNT(*) FROM pg_statistic_ext s
JOIN pg_inherits i ON i.inhrelid = s.stxrelid
WHERE i.inhparent = 'fact_records'::regclass`); got != 48 {
		t.Fatalf("extended statistics objects on 8 leaves = %d, want 48", got)
	}
	var viewopts string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(array_to_string(c.reloptions, ','), '') FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = 'container_image_identity_current_supports' AND n.nspname = current_schema()`).Scan(&viewopts); err != nil {
		t.Fatalf("probe rebound view: %v", err)
	}
	if !strings.Contains(viewopts, "security_invoker=true") {
		t.Fatalf("rebound view reloptions = %q, want security_invoker=true", viewopts)
	}
}
