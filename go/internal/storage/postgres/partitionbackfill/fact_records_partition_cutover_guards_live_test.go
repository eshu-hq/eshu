// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// cutoverDefinitionByName locates one bootstrap definition for surgical
// re-application (the 515, 516, 517, 517b, 522 idempotency set).
func cutoverDefinitionByName(t *testing.T, name string) postgres.Definition {
	t.Helper()
	for _, def := range postgres.BootstrapDefinitionsWithoutContentSearchIndexes() {
		if def.Name == name {
			return def
		}
	}
	t.Fatalf("migration %q missing from bootstrap definitions", name)
	return postgres.Definition{}
}

func TestFactRecordsPartitionCutoverFailClosedLive(t *testing.T) {
	t.Run("ready marker missing", func(t *testing.T) {
		ctx, db, _ := openCutoverLiveDB(t, "part_cut_g_a", applyPartitionBackfillBootstrapPreCutover)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-guard", "gen-guard")
		insertPartitionShadowFactRow(t, ctx, db, "scope-guard", "gen-guard", "guard-00", "file", "")
		err := applyCutoverMigrationAlone(ctx, db)
		if err == nil || !strings.Contains(err.Error(), "ready marker") {
			t.Fatalf("cutover without backfill = %v, want ready-marker refusal", err)
		}
		assertCutoverRelkind(t, ctx, db, "r")
	})
	t.Run("pending delta row", func(t *testing.T) {
		ctx, db, _ := openCutoverLiveDB(t, "part_cut_g_b", applyPartitionBackfillBootstrapPreCutover)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-guard", "gen-guard")
		insertPartitionShadowFactRow(t, ctx, db, "scope-guard", "gen-guard", "guard-00", "file", "")
		runCutoverBackfillToReady(t, ctx, db)
		if _, err := db.ExecContext(ctx, `INSERT INTO fact_records_partition_delta (domain_family, fact_id, op) VALUES ('code', 'sabotage-1', 'I')`); err != nil {
			t.Fatalf("plant delta row: %v", err)
		}
		err := applyCutoverMigrationAlone(ctx, db)
		if err == nil || !strings.Contains(err.Error(), "still holds rows") {
			t.Fatalf("cutover with pending delta = %v, want drain refusal", err)
		}
		assertCutoverRelkind(t, ctx, db, "r")
	})
	t.Run("shadow foreign key dropped", func(t *testing.T) {
		ctx, db, _ := openCutoverLiveDB(t, "part_cut_g_c", applyPartitionBackfillBootstrapPreCutover)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-guard", "gen-guard")
		insertPartitionShadowFactRow(t, ctx, db, "scope-guard", "gen-guard", "guard-00", "file", "")
		runCutoverBackfillToReady(t, ctx, db)
		if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records_partition_shadow DROP CONSTRAINT fact_records_scope_id_fkey`); err != nil {
			t.Fatalf("drop shadow FK: %v", err)
		}
		err := applyCutoverMigrationAlone(ctx, db)
		if err == nil || !strings.Contains(err.Error(), "fact_records_scope_id_fkey") {
			t.Fatalf("cutover with dropped FK = %v, want FK refusal", err)
		}
		assertCutoverRelkind(t, ctx, db, "r")
	})
	t.Run("empty database backfill then cutover", func(t *testing.T) {
		ctx, db, _ := openCutoverLiveDB(t, "part_cut_g_e", applyPartitionBackfillBootstrapPreCutover)
		// No rows seeded: partitionbackfill converges trivially on the
		// empty database and adds both outbound FKs NOT VALID, so the
		// 522 fresh path must VALIDATE them instead of dying with
		// 42710 on a bare ADD CONSTRAINT.
		runCutoverBackfillToReady(t, ctx, db)
		if err := applyCutoverMigrationAlone(ctx, db); err != nil {
			t.Fatalf("cutover after empty-DB backfill = %v, want a clean commit without 42710", err)
		}
		assertCutoverRelkind(t, ctx, db, "p")
		pinCutoverCatalogCounts(t, ctx, db)
	})
	t.Run("shadow index dropped", func(t *testing.T) {
		ctx, db, _ := openCutoverLiveDB(t, "part_cut_g_d", applyPartitionBackfillBootstrapPreCutover)
		seedPartitionShadowScopeGen(t, ctx, db, "scope-guard", "gen-guard")
		insertPartitionShadowFactRow(t, ctx, db, "scope-guard", "gen-guard", "guard-00", "file", "")
		runCutoverBackfillToReady(t, ctx, db)
		var doomed string
		if err := db.QueryRowContext(ctx, `
SELECT c.relname FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_class tt ON tt.oid = i.indrelid
WHERE tt.relname = 'fact_records_partition_shadow_code'
  AND tt.relnamespace = current_schema()::regnamespace
  AND NOT c.relispartition AND NOT i.indisprimary
ORDER BY c.relname LIMIT 1`).Scan(&doomed); err != nil {
			t.Fatalf("find doomed leaf index: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DROP INDEX `+quoteLiveIdent(doomed)); err != nil {
			t.Fatalf("drop shadow leaf index: %v", err)
		}
		err := applyCutoverMigrationAlone(ctx, db)
		if err == nil || !strings.Contains(err.Error(), "planned leaf index") {
			t.Fatalf("cutover with dropped index = %v, want planned-index refusal", err)
		}
		assertCutoverRelkind(t, ctx, db, "r")
	})
}

func TestFactRecordsPartitionCutoverIdempotentReapplyLive(t *testing.T) {
	ctx, db, _ := openCutoverLiveDB(t, "part_cut_re", applyCutoverFullBootstrap)
	reapply := []postgres.Definition{
		cutoverDefinitionByName(t, "fact_records_domain_family_not_null_not_valid"),
		cutoverDefinitionByName(t, "fact_records_domain_family_not_null_validate"),
		cutoverDefinitionByName(t, "fact_records_partition_shadow"),
		cutoverDefinitionByName(t, "fact_records_partition_delta_trigger"),
		cutoverDefinitionByName(t, "fact_records_partition_cutover"),
	}
	for i := 0; i < 2; i++ {
		if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, reapply); err != nil {
			t.Fatalf("re-apply pass %d: %v", i, err)
		}
		assertCutoverRelkind(t, ctx, db, "p")
	}
	if got := queryPartitionInt(t, ctx, db, `
SELECT COUNT(*) FROM pg_inherits i
JOIN pg_class p ON p.oid = i.inhparent
WHERE p.relname = 'fact_records' AND p.relnamespace = current_schema()::regnamespace`); got != 8 {
		t.Fatalf("leaves after re-apply = %d, want 8", got)
	}
}

func TestFactRecordsPartitionCutoverPublicBranchLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the public-schema cutover proof")
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the public-schema cutover proof on a disposable PostgreSQL database")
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
	seedPartitionShadowScopeGen(t, ctx, pdb, "scope-pubcut", "gen-pubcut")
	for _, family := range partitionShadowFamilies {
		for i := 0; i < 2; i++ {
			insertPartitionShadowFactRow(t, ctx, pdb, "scope-pubcut", "gen-pubcut",
				"pubcut-"+family+"-0"+string(rune('0'+i)), partitionShadowSeedKinds[family], "")
		}
	}
	before := cutoverRowFingerprint(t, ctx, pdb)
	authorizeDef := `SELECT pg_get_functiondef(p.oid) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'eshu_security' AND p.proname = 'authorize_static_impact_public_v1'`
	var funcBefore string
	if err := pdb.QueryRowContext(ctx, authorizeDef).Scan(&funcBefore); err != nil {
		t.Fatalf("read authorize function pre-cutover: %v", err)
	}
	runCutoverBackfillToReady(t, ctx, pdb)
	// Multi-grantor ACL fixtures (hyphenated/uppercase roles, table and
	// column grants, WITH GRANT OPTION chains, PUBLIC) planted before
	// the cutover; parity is verified after it.
	aclBefore := plantCutoverGrantFixtures(t, ctx, pdb)
	if err := applyCutoverMigrationAlone(ctx, pdb); err != nil {
		t.Fatalf("apply 522 on populated public schema: %v", err)
	}
	var funcAfter string
	if err := pdb.QueryRowContext(ctx, authorizeDef).Scan(&funcAfter); err != nil {
		t.Fatalf("read authorize function post-cutover: %v", err)
	}
	if funcAfter != funcBefore {
		t.Fatal("authorize_static_impact_public_v1 definition changed across cutover")
	}
	if _, err := pdb.ExecContext(ctx, `SELECT eshu_security.authorize_static_impact_public_v1('s', 'g', 0, '[]'::jsonb, 0, '00000000-0000-0000-0000-000000000000')`); err == nil || strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("authorize post-cutover call = %v, want a domain error proving the refreshed body executes", err)
	}
	var relkind string
	if err := pdb.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = 'public.fact_records'::regclass`).Scan(&relkind); err != nil {
		t.Fatalf("probe public fact_records: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("public.fact_records relkind = %q, want 'p'", relkind)
	}
	if after := cutoverRowFingerprint(t, ctx, pdb); after != before {
		t.Fatalf("public row fingerprint changed:\nbefore: %s\nafter:  %s", before, after)
	}
	leaves := queryPartitionStrings(t, ctx, pdb, `
SELECT c.relname FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
JOIN pg_class p ON p.oid = i.inhparent
JOIN pg_namespace n ON n.oid = p.relnamespace
WHERE p.relname = 'fact_records' AND n.nspname = 'public'
ORDER BY c.relname`)
	if len(leaves) != 8 {
		t.Fatalf("public leaves = %v, want 8", leaves)
	}
	if got := queryPartitionInt(t, ctx, pdb, `SELECT COUNT(*) FROM pg_namespace WHERE nspname = 'eshu_partition_stage'`); got != 0 {
		t.Fatalf("eshu_partition_stage survives populated cutover, want dropped")
	}
	if got := queryPartitionInt(t, ctx, pdb, `SELECT COUNT(*) FROM eshu_partition_cutover_old.fact_records`); got != 16 {
		t.Fatalf("rollback table holds %d rows, want 16", got)
	}
	if got := queryPartitionInt(t, ctx, pdb, `
SELECT COUNT(*) FROM pg_trigger WHERE tgrelid = 'public.fact_records'::regclass
  AND tgname = 'fact_records_partition_delta_capture_trg'`); got != 0 {
		t.Fatalf("delta capture trigger survives public cutover, want dropped")
	}
	if got := queryPartitionInt(t, ctx, pdb, `SELECT COUNT(*) FROM public.container_image_identity_current_supports`); got != 0 {
		t.Fatalf("rebound public view returns %d rows, want 0", got)
	}
	pinCutoverCatalogCounts(t, ctx, pdb)
	proveCutoverGrantParity(t, ctx, pdb, aclBefore)
	proveCutoverIndexParityPublicVsIsolated(t, ctx, pdb)
}

// cutoverGrantFixtureRoles are the cluster-global roles the cutover ACL
// proofs plant. Each proof drops them in Cleanup (a disposable database
// drop does not remove cluster-global roles).
var cutoverGrantFixtureRoles = []string{`"eshu-zz-hyphen-role"`, `cutover_alice_522`, `cutover_reader_522`, `cutover_zoe_522`, `"Cutover_Role_Up"`}

// plantCutoverGrantFixtures creates hyphenated/uppercase reader roles and
// a multi-grantor ACL on public fact_records (table grants with a 2-hop
// out-of-order WITH GRANT OPTION delegation chain that exercises PG's
// WARNING-not-42501 path when a grantor already holds another privilege,
// column grants with a 2-hop out-of-order chain, and a PUBLIC grant),
// then returns the sorted pre-cutover privilege keys.
func plantCutoverGrantFixtures(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatalf("grant fixture %q: %v", query, err)
		}
	}
	for _, role := range cutoverGrantFixtureRoles {
		exec(`DROP ROLE IF EXISTS ` + role)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, role := range cutoverGrantFixtureRoles {
			_, _ = db.ExecContext(cleanupCtx, `DROP ROLE IF EXISTS `+role)
		}
	})
	for _, role := range cutoverGrantFixtureRoles {
		exec(`CREATE ROLE ` + role + ` NOLOGIN`)
	}
	exec(`GRANT SELECT ON fact_records TO "eshu-zz-hyphen-role" WITH GRANT OPTION`)
	exec(`GRANT SELECT ON fact_records TO PUBLIC`)
	execInRole(t, ctx, db, "eshu-zz-hyphen-role", `GRANT SELECT ON fact_records TO cutover_reader_522`)
	// 2-hop out-of-order table chain: cutover_alice_522 < cutover_zoe_522
	// alphabetically, and alice holds INSERT WITH GRANT OPTION so pass 1
	// replays alice->reader SELECT before zoe->alice SELECT lands, hitting
	// PG's WARNING: no privileges were granted (not 42501).
	exec(`GRANT INSERT ON fact_records TO cutover_alice_522 WITH GRANT OPTION`)
	exec(`GRANT SELECT ON fact_records TO cutover_zoe_522 WITH GRANT OPTION`)
	execInRole(t, ctx, db, "cutover_zoe_522", `GRANT SELECT ON fact_records TO cutover_alice_522 WITH GRANT OPTION`)
	execInRole(t, ctx, db, "cutover_alice_522", `GRANT SELECT ON fact_records TO cutover_reader_522 WITH GRANT OPTION`)
	// Column chains: 1-hop uppercase role + 2-hop out-of-order chain where
	// alice already holds table-level privileges before column replay starts.
	exec(`GRANT SELECT (payload), UPDATE (payload) ON fact_records TO "Cutover_Role_Up" WITH GRANT OPTION`)
	execInRole(t, ctx, db, "Cutover_Role_Up", `GRANT SELECT (payload) ON fact_records TO cutover_reader_522`)
	exec(`GRANT SELECT (payload) ON fact_records TO cutover_zoe_522 WITH GRANT OPTION`)
	execInRole(t, ctx, db, "cutover_zoe_522", `GRANT SELECT (payload) ON fact_records TO cutover_alice_522 WITH GRANT OPTION`)
	execInRole(t, ctx, db, "cutover_alice_522", `GRANT SELECT (payload) ON fact_records TO cutover_reader_522 WITH GRANT OPTION`)
	return cutoverACLKeys(t, ctx, db, "public.fact_records")
}

// execInRole runs one statement as role inside a committed transaction
// (SET LOCAL ends at COMMIT, so the pooled connection is unaffected).
func execInRole(t *testing.T, ctx context.Context, db *sql.DB, role, stmt string) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin as-role tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL ROLE `+quoteLiveIdent(role)); err != nil {
		t.Fatalf("SET LOCAL ROLE %s: %v", role, err)
	}
	if _, err := tx.ExecContext(ctx, stmt); err != nil {
		t.Fatalf("as-role %s statement: %v", role, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit as-role tx: %v", err)
	}
}

// cutoverACLKeys renders the sorted normalized privilege set of one
// table the same way 522's post-replay verification does: T|<grantor>|
// <grantee|PUBLIC>|<priv>|<grantable> rows for relacl plus C|<column>|...
// rows for per-column attacl.
func cutoverACLKeys(t *testing.T, ctx context.Context, db *sql.DB, tableRegclass string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT 'T|' || (SELECT rolname FROM pg_roles WHERE oid = g.grantor) || '|' ||
       CASE WHEN g.grantee = 0 THEN 'PUBLIC' ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END || '|' ||
       g.privilege_type || '|' || g.is_grantable::text
FROM aclexplode((SELECT relacl FROM pg_class WHERE oid = $1::regclass)) AS g
UNION ALL
SELECT 'C|' || a.attname || '|' || (SELECT rolname FROM pg_roles WHERE oid = g.grantor) || '|' ||
       CASE WHEN g.grantee = 0 THEN 'PUBLIC' ELSE (SELECT rolname FROM pg_roles WHERE oid = g.grantee) END || '|' ||
       g.privilege_type || '|' || g.is_grantable::text
FROM pg_attribute a, aclexplode(a.attacl) AS g
WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped AND a.attacl IS NOT NULL`,
		tableRegclass)
	if err != nil {
		t.Fatalf("read ACL keys for %s: %v", tableRegclass, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan ACL key for %s: %v", tableRegclass, err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate ACL keys for %s: %v", tableRegclass, err)
	}
	slices.Sort(out)
	return out
}

// proveCutoverGrantParity requires the post-cutover privilege set on
// public fact_records to equal the captured pre-cutover set exactly,
// and requires the interesting fixture entries to be present (so a
// symmetrically empty capture cannot pass vacuously).
func proveCutoverGrantParity(t *testing.T, ctx context.Context, db *sql.DB, before []string) {
	t.Helper()
	var owner string
	if err := db.QueryRowContext(ctx, `SELECT current_user`).Scan(&owner); err != nil {
		t.Fatalf("read current_user for ACL parity: %v", err)
	}
	for _, want := range []string{
		`T|` + owner + `|eshu-zz-hyphen-role|SELECT|true`,
		`T|` + owner + `|PUBLIC|SELECT|false`,
		`T|eshu-zz-hyphen-role|cutover_reader_522|SELECT|false`,
		`T|` + owner + `|cutover_alice_522|INSERT|true`,
		`T|` + owner + `|cutover_zoe_522|SELECT|true`,
		`T|cutover_zoe_522|cutover_alice_522|SELECT|true`,
		`T|cutover_alice_522|cutover_reader_522|SELECT|true`,
		`C|payload|` + owner + `|Cutover_Role_Up|SELECT|true`,
		`C|payload|` + owner + `|Cutover_Role_Up|UPDATE|true`,
		`C|payload|Cutover_Role_Up|cutover_reader_522|SELECT|false`,
		`C|payload|` + owner + `|cutover_zoe_522|SELECT|true`,
		`C|payload|cutover_zoe_522|cutover_alice_522|SELECT|true`,
		`C|payload|cutover_alice_522|cutover_reader_522|SELECT|true`,
	} {
		if !slices.Contains(before, want) {
			t.Fatalf("pre-cutover ACL keys missing %q:\n%v", want, before)
		}
	}
	after := cutoverACLKeys(t, ctx, db, "public.fact_records")
	if !slices.Equal(before, after) {
		t.Fatalf("post-cutover ACL parity mismatch:\nbefore: %v\nafter:  %v", before, after)
	}
}

// cutoverParityLeafTables are the 9 fact_records relations whose index
// names must match exactly between the public and isolated cutovers.
var cutoverParityLeafTables = []string{
	"fact_records", "fact_records_code", "fact_records_documentation",
	"fact_records_cloud_infra", "fact_records_identity_secrets",
	"fact_records_kubernetes_runtime", "fact_records_supply_chain",
	"fact_records_operations", "fact_records_reducer_derived",
}

// cutoverIndexNames lists sorted valid index names on the 9 cutover
// tables in schema, excluding (auto=false) or selecting only
// (auto=true) PostgreSQL's auto partition-child indexes.
func cutoverIndexNames(t *testing.T, ctx context.Context, db *sql.DB, schema string, auto bool) []string {
	t.Helper()
	relpred := `AND NOT c.relispartition`
	if auto {
		relpred = `AND c.relispartition`
	}
	rows, err := db.QueryContext(ctx, `
SELECT c.relname
FROM pg_class c
JOIN pg_index i ON i.indexrelid = c.oid
JOIN pg_class t ON t.oid = i.indrelid
JOIN pg_namespace n ON n.oid = t.relnamespace
WHERE n.nspname = $1
  AND t.relname = ANY ($2)
  AND i.indisvalid
  `+relpred+`
ORDER BY 1`, schema, array.StringArray(cutoverParityLeafTables))
	if err != nil {
		t.Fatalf("list cutover index names in %s: %v", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan cutover index name in %s: %v", schema, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate cutover index names in %s: %v", schema, err)
	}
	return out
}

// proveCutoverIndexParityPublicVsIsolated cuts over one isolated schema
// over the same populated shape and requires its planned (non-auto)
// index names to equal public's exactly — including the 61-63 byte
// names the sh_ prefix truncates — while auto partition children (which
// PostgreSQL derives from the leaf names, so isolated can never spell
// them exactly like public) must match in count with no shadow naming
// left behind.
func proveCutoverIndexParityPublicVsIsolated(t *testing.T, ctx context.Context, pdb *sql.DB) {
	t.Helper()
	publicIdx := cutoverIndexNames(t, ctx, pdb, "public", false)
	isoCtx, isoDB, isoSchema := openCutoverLiveDB(t, "part_cut_iso_par", applyPartitionBackfillBootstrapPreCutover)
	seedPartitionShadowScopeGen(t, isoCtx, isoDB, "scope-isopar", "gen-isopar")
	for _, family := range partitionShadowFamilies {
		insertPartitionShadowFactRow(t, isoCtx, isoDB, "scope-isopar", "gen-isopar",
			"isopar-"+family, partitionShadowSeedKinds[family], "")
	}
	runCutoverBackfillToReady(t, isoCtx, isoDB)
	if err := applyCutoverMigrationAlone(isoCtx, isoDB); err != nil {
		t.Fatalf("apply 522 on populated isolated schema: %v", err)
	}
	isoIdx := cutoverIndexNames(t, isoCtx, isoDB, isoSchema, false)
	if !slices.Equal(publicIdx, isoIdx) {
		publicOnly, isolatedOnly := cutoverIndexNameDiff(publicIdx, isoIdx)
		t.Fatalf("public/isolated index name parity mismatch:\npublic-only: %v\nisolated-only: %v", publicOnly, isolatedOnly)
	}
	for _, want := range []string{
		"fact_records_terraform_state_resource_multicloud_identity_idx",
		"fact_records_sbom_attestation_attachments_repository_anchor_idx",
		"fact_records_sbom_attestation_attachments_workload_anchor_idx",
		"fact_records_sbom_attestation_attachments_service_anchor_idx",
	} {
		if !slices.Contains(publicIdx, want) {
			t.Fatalf("public cutover index names missing %q", want)
		}
		if !slices.Contains(isoIdx, want) {
			t.Fatalf("isolated cutover index names missing %q (P1-1 truncation)", want)
		}
	}
	publicAuto := cutoverIndexNames(t, ctx, pdb, "public", true)
	isoAuto := cutoverIndexNames(t, isoCtx, isoDB, isoSchema, true)
	if len(publicAuto) != len(isoAuto) {
		t.Fatalf("auto partition-child index counts differ: public=%d isolated=%d", len(publicAuto), len(isoAuto))
	}
	for _, name := range isoAuto {
		if strings.Contains(name, "partition_shadow") {
			t.Fatalf("isolated auto child index %q kept shadow naming", name)
		}
	}
}

// cutoverExecutorDSN derives a TCP DSN for user against the disposable
// database pdb is connected to, preserving the base DSN's host, port,
// and query parameters.
func cutoverExecutorDSN(t *testing.T, ctx context.Context, pdb *sql.DB, baseDSN, user, password string) string {
	t.Helper()
	var dbName string
	if err := pdb.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatalf("read disposable database name: %v", err)
	}
	parsed, err := url.Parse(strings.TrimSpace(baseDSN))
	if err != nil {
		t.Fatalf("parse base DSN: %v", err)
	}
	parsed.User = url.UserPassword(user, password)
	parsed.Path = "/" + dbName
	return parsed.String()
}

// TestFactRecordsPartitionCutoverNonSuperuserExecutorLive proves 522's
// grant replay under a non-superuser owner executor on a disposable
// public database: the executor bootstraps, seeds, and backfills as
// itself; a grant whose grantor the executor cannot assume refuses with
// the membership message; after the admin grants membership the retry
// commits with exact ACL parity.
func TestFactRecordsPartitionCutoverNonSuperuserExecutorLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the non-superuser cutover proof")
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run the non-superuser cutover proof on a disposable PostgreSQL database")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	const execUser = "cutover_exec_522"
	execPassword := fmt.Sprintf("cutover-%d", time.Now().UnixNano())
	const hyphenRole = `"eshu-zz-hyphen-exec"`
	const outsideRole = `cutover_outsider_522`
	const grantorRole = `cutover_grantor_522`
	ctx, pdb := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 10*time.Minute, func(ctx context.Context, database *sql.DB) error {
		var dbName string
		if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
			return err
		}
		for _, stmt := range []string{
			`DROP ROLE IF EXISTS ` + execUser,
			`DROP ROLE IF EXISTS ` + hyphenRole,
			`DROP ROLE IF EXISTS ` + outsideRole,
			`DROP ROLE IF EXISTS ` + grantorRole,
			`CREATE ROLE ` + execUser + ` LOGIN PASSWORD '` + execPassword + `'`,
			`CREATE ROLE ` + hyphenRole + ` NOLOGIN`,
			`CREATE ROLE ` + outsideRole + ` NOLOGIN`,
			`CREATE ROLE ` + grantorRole + ` NOLOGIN`,
			`GRANT CREATE ON DATABASE ` + quoteLiveIdent(dbName) + ` TO ` + execUser,
			`GRANT CREATE ON SCHEMA public TO ` + execUser,
			`GRANT ` + hyphenRole + ` TO ` + execUser,
		} {
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("executor role setup %q: %w", stmt, err)
			}
		}
		return nil
	})
	// Roles are cluster-global: revoke, drop owned objects, and drop the
	// roles while the disposable database still exists (this Cleanup runs
	// before the helper's database drop).
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var dbName string
		if err := pdb.QueryRowContext(cleanupCtx, `SELECT current_database()`).Scan(&dbName); err != nil {
			return
		}
		_, _ = pdb.ExecContext(cleanupCtx, `REVOKE ALL ON SCHEMA public FROM `+execUser)
		_, _ = pdb.ExecContext(cleanupCtx, `REVOKE ALL ON DATABASE `+quoteLiveIdent(dbName)+` FROM `+execUser)
		_, _ = pdb.ExecContext(cleanupCtx, `DROP OWNED BY `+execUser)
		for _, role := range []string{execUser, hyphenRole, outsideRole, grantorRole} {
			_, _ = pdb.ExecContext(cleanupCtx, `DROP ROLE IF EXISTS `+role)
		}
	})
	execDB, err := sql.Open("pgx", cutoverExecutorDSN(t, ctx, pdb, dsn, execUser, execPassword))
	if err != nil {
		t.Fatalf("open executor db: %v", err)
	}
	defer func() { _ = execDB.Close() }()
	var executorName string
	var executorSuper bool
	if err := execDB.QueryRowContext(ctx, `SELECT current_user, (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)`).Scan(&executorName, &executorSuper); err != nil {
		t.Fatalf("probe executor identity: %v", err)
	}
	if executorName != execUser || executorSuper {
		t.Fatalf("executor identity = (%q, superuser=%v), want (%q, false)", executorName, executorSuper, execUser)
	}
	applyPartitionBackfillBootstrapPreCutover(t, ctx, execDB)
	seedPartitionShadowScopeGen(t, ctx, execDB, "scope-nscut", "gen-nscut")
	for _, family := range partitionShadowFamilies {
		insertPartitionShadowFactRow(t, ctx, execDB, "scope-nscut", "gen-nscut",
			"nscut-"+family, partitionShadowSeedKinds[family], "")
	}
	runCutoverBackfillToReady(t, ctx, execDB)
	// A grant the executor cannot assume yet (delegated by a grantor
	// role outside the executor's membership) plus a hyphenated chain
	// the executor owns.
	if _, err := execDB.ExecContext(ctx, `GRANT SELECT ON fact_records TO `+grantorRole+` WITH GRANT OPTION`); err != nil {
		t.Fatalf("executor grants to grantor role: %v", err)
	}
	execInRole(t, ctx, pdb, "cutover_grantor_522", `GRANT SELECT ON public.fact_records TO `+outsideRole)
	if _, err := execDB.ExecContext(ctx, `GRANT SELECT ON fact_records TO `+hyphenRole+` WITH GRANT OPTION`); err != nil {
		t.Fatalf("executor grants to hyphen role: %v", err)
	}
	execInRole(t, ctx, execDB, "eshu-zz-hyphen-exec", `GRANT SELECT ON fact_records TO `+outsideRole)
	before := cutoverACLKeys(t, ctx, execDB, "public.fact_records")
	for _, want := range []string{
		`T|cutover_exec_522|cutover_grantor_522|SELECT|true`,
		`T|cutover_grantor_522|cutover_outsider_522|SELECT|false`,
		`T|cutover_exec_522|eshu-zz-hyphen-exec|SELECT|true`,
		`T|eshu-zz-hyphen-exec|cutover_outsider_522|SELECT|false`,
	} {
		if !slices.Contains(before, want) {
			t.Fatalf("pre-cutover ACL keys missing %q:\n%v", want, before)
		}
	}
	if err := applyCutoverMigrationAlone(ctx, execDB); err == nil ||
		!strings.Contains(err.Error(), "cannot assume grantor role") ||
		!strings.Contains(err.Error(), "cutover_grantor_522") {
		t.Fatalf("cutover without grantor membership = %v, want the membership refusal", err)
	}
	assertCutoverRelkind(t, ctx, execDB, "r")
	if _, err := pdb.ExecContext(ctx, `GRANT `+grantorRole+` TO `+execUser); err != nil {
		t.Fatalf("admin grants grantor membership: %v", err)
	}
	if err := applyCutoverMigrationAlone(ctx, execDB); err != nil {
		t.Fatalf("cutover retry after membership grant: %v", err)
	}
	assertCutoverRelkind(t, ctx, execDB, "p")
	after := cutoverACLKeys(t, ctx, execDB, "public.fact_records")
	if !slices.Equal(before, after) {
		t.Fatalf("post-cutover ACL parity mismatch:\nbefore: %v\nafter:  %v", before, after)
	}
	pinCutoverCatalogCounts(t, ctx, execDB)
}

// cutoverIndexNameDiff reports the sorted set differences between two
// sorted index-name lists.
func cutoverIndexNameDiff(publicIdx, isoIdx []string) (publicOnly, isolatedOnly []string) {
	inIso := make(map[string]bool, len(isoIdx))
	for _, name := range isoIdx {
		inIso[name] = true
	}
	inPublic := make(map[string]bool, len(publicIdx))
	for _, name := range publicIdx {
		inPublic[name] = true
	}
	for _, name := range publicIdx {
		if !inIso[name] {
			publicOnly = append(publicOnly, name)
		}
	}
	for _, name := range isoIdx {
		if !inPublic[name] {
			isolatedOnly = append(isolatedOnly, name)
		}
	}
	return publicOnly, isolatedOnly
}
