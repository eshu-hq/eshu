// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// Seeded rows for the #12940 stop-write backfill proof. Each guarded row is
// blocked by exactly one trigger function, so a rejection names its source:
//   - stopWriteFindingRow: 358 (every reducer_supply_chain_impact_finding row).
//   - stopWriteV2Row: 092 (scope A holds an active digest_v3 set; v2 payloads
//     skip 513's WHEN clause).
//   - stopWriteLegacyRow: 513 (scope B/generation B has a cutover row; scope B
//     holds no active set, so 092 passes).
//   - stopWriteControlRow: a legacy row in neutral scope C that no trigger
//     rejects, the positive control for the advisory-lock probe.
//   - stopWritePlainRow: an unguarded kind.
//   - stopWriteManifestRow, stopWriteRegistryRow: a dependency Variable
//     content_entity and a package_registry.package row, which 143's AFTER
//     UPDATE trigger dirty-marks through 139's function; stopWriteFindingRow
//     is also the row 338's AFTER UPDATE trigger dirty-marks.
const (
	stopWriteScopeA      = "repository:12940-active-set"
	stopWriteScopeB      = "repository:12940-cutover"
	stopWriteScopeC      = "repository:12940-neutral"
	stopWriteGenerationA = "generation:12940-active-set"
	stopWriteGenerationB = "generation:12940-cutover"
	stopWriteGenerationC = "generation:12940-neutral"

	stopWriteFindingRow  = "12940:supply-chain-finding"
	stopWriteV2Row       = "12940:identity-v2"
	stopWriteLegacyRow   = "12940:identity-legacy-cutover"
	stopWriteControlRow  = "12940:identity-legacy-control"
	stopWritePlainRow    = "12940:plain"
	stopWriteManifestRow = "12940:manifest-dependency"
	stopWriteRegistryRow = "12940:registry-package"

	stopWriteFindingMessage = "reducer_supply_chain_impact_finding fact_records writes are stopped: findings are stored in supply_chain_impact_finding_supports (#10880)"
	stopWriteV2Message      = "reducer_container_image_identity fact_records writes are disabled for a digest_v3-capable scope"
	stopWriteLegacyMessage  = "legacy container image identity writer is incompatible with completed image_ref_v2 cutover"
	stopWriteIsolationMsg   = "legacy container image identity writes require read committed isolation during image_ref_v2 cutover"

	stopWriteFindingConstraint = "fact_records_reject_supply_chain_impact_finding"

	// stopWriteBackfillRowSQL sets only domain_family on one NULL row,
	// exercising migration 523b's domain_family-only backfill guard.
	stopWriteBackfillRowSQL = `UPDATE fact_records SET domain_family = fact_domain_family(fact_kind) WHERE fact_id = $1 AND domain_family IS NULL`
)

// stopWriteGuardedTriggers are the three stop-write fact_records triggers
// 523b rewires; the seed disables them to write historical rows.
var stopWriteGuardedTriggers = []string{
	"fact_records_reject_supply_chain_impact_finding",
	"fact_records_reject_container_image_identity_v2",
	"fact_records_legacy_container_image_identity_cutover_guard_row",
}

// stopWriteFunctionNames are the five functions migration 523b replaces:
// every function a non-internal fact_records row trigger runs except 517b's
// delta capture, which must record the backfill.
var stopWriteFunctionNames = []string{
	"guard_legacy_container_image_identity_row",
	"package_manifest_consumption_keys_mark_dirty",
	"reject_container_image_identity_fact_record_write",
	"reject_supply_chain_impact_finding_fact_record_write",
	"supply_chain_impact_finding_supports_mark_dirty",
}

// stopWriteFunctionNamesAfter543 are the four surviving functions after
// migration 543 drops the supports mark-dirty function and its triggers.
var stopWriteFunctionNamesAfter543 = []string{
	"guard_legacy_container_image_identity_row",
	"package_manifest_consumption_keys_mark_dirty",
	"reject_container_image_identity_fact_record_write",
	"reject_supply_chain_impact_finding_fact_record_write",
}

const (
	stopWriteSupportsFunction = "supply_chain_impact_finding_supports_mark_dirty"
	stopWriteManifestFunction = "package_manifest_consumption_keys_mark_dirty"
)

// openStopWriteBackfillSchema returns a connection pinned to a fresh isolated
// schema on ESHU_POSTGRES_DSN, dropped at cleanup.
func openStopWriteBackfillSchema(t *testing.T, ctx context.Context, label string) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12940 stop-write backfill proof on live PostgreSQL")
	}
	schema := fmt.Sprintf("eshu_12940_%s_%d", label, time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create isolated schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE"); err != nil {
			t.Errorf("drop isolated schema %s: %v", schema, err)
		}
	})
	return openActiveOCIWarningIndexProofDB(t, activeOCIWarningIndexSchemaDSN(t, dsn, schema))
}

// splitStopWriteBootstrap splits the isolated bootstrap into the pre-515
// prefix, the remainder a populated mid-backfill database ran before 523b
// shipped (515..523 through the real deferral loop, without 523b and 524),
// and 523b itself.
func splitStopWriteBootstrap(t *testing.T, ctx context.Context, exec SQLDB) (prefix, rest []Definition, m523b Definition) {
	t.Helper()
	definitions := skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx, exec, BootstrapDefinitions(), slog.Default())
	cut := -1
	for i, def := range definitions {
		if def.Name == "fact_records_domain_family_not_null_not_valid" {
			cut = i
			break
		}
	}
	if cut < 0 {
		t.Fatal("migration 515 missing from bootstrap definitions")
	}
	prefix = definitions[:cut]
	saw524 := false
	for _, def := range definitions[cut:] {
		if def.Name == "fact_records_partition_cutover" {
			saw524 = true
			break
		}
		if def.Name == "fact_records_stop_write_triggers_allow_domain_family_backfill" {
			m523b = def
			continue
		}
		rest = append(rest, def)
	}
	if !saw524 || m523b.Name == "" {
		t.Fatalf("bootstrap definitions miss 524 (%t) or 523b (%q)", saw524, m523b.Name)
	}
	return prefix, rest, m523b
}

func applyStopWriteDefinitions(t *testing.T, ctx context.Context, exec SQLDB, defs []Definition, desc string) {
	t.Helper()
	if err := applyBootstrapDefinitionsWith(ctx, exec, defs, slog.Default(), schemaBootstrapCoordination{}); err != nil {
		t.Fatalf("apply %s: %v", desc, err)
	}
}

func mustExecStopWrite(t *testing.T, ctx context.Context, db *sql.DB, desc, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("%s: %v", desc, err)
	}
}

// seedStopWriteBlockingState creates scopes A/B/C and their generations, an
// active digest_v3 support set on scope A, and a cutover row on scope B.
func seedStopWriteBlockingState(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for scope, generation := range map[string]string{
		stopWriteScopeA: stopWriteGenerationA,
		stopWriteScopeB: stopWriteGenerationB,
		stopWriteScopeC: stopWriteGenerationC,
	} {
		seedContainerImageIdentityAckScope(t, ctx, db, scope)
		seedContainerImageIdentityAckGeneration(t, ctx, db, scope, generation)
	}
	mustExecStopWrite(t, ctx, db, "seed scope A support set", `
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
VALUES (sha256('12940-set'::bytea), $1, sha256('12940-hash'::bytea), 0)`, stopWriteScopeA)
	mustExecStopWrite(t, ctx, db, "activate scope A support set", `
INSERT INTO container_image_identity_scope_state (scope_id, active_generation_id, activation_epoch, active_set_id)
VALUES ($1, $2, nextval('container_image_identity_activation_epoch_seq'), sha256('12940-set'::bytea))
ON CONFLICT (scope_id) DO UPDATE
SET active_generation_id = EXCLUDED.active_generation_id,
    active_set_id = EXCLUDED.active_set_id`, stopWriteScopeA, stopWriteGenerationA)
	// The cutover marker guard demands a claimed work item; the row only has
	// to exist for 513's lookup, so the guard is disabled around the insert.
	mustExecStopWrite(t, ctx, db, "seed scope B cutover", `
ALTER TABLE container_image_identity_cutovers DISABLE TRIGGER container_image_identity_cutover_marker_guard;
INSERT INTO container_image_identity_cutovers (scope_id, generation_id, activated_by_work_item_id, activated_by_claim_epoch)
VALUES ('`+stopWriteScopeB+`', '`+stopWriteGenerationB+`', 'work-12940-cutover', 1);
ALTER TABLE container_image_identity_cutovers ENABLE TRIGGER container_image_identity_cutover_marker_guard;`)
}

// seedStopWriteFactRows writes the historical rows with the three stop-write
// triggers disabled, the way rows written before those triggers existed sit
// in a live database, then re-enables them and checks they are enabled.
// domainFamily is NULL on the pre-524 heap and the resolved family after.
func seedStopWriteFactRows(t *testing.T, ctx context.Context, db *sql.DB, nullFamily bool) {
	t.Helper()
	alter := func(verb string) {
		for _, trigger := range stopWriteGuardedTriggers {
			mustExecStopWrite(t, ctx, db, verb+" "+trigger, "ALTER TABLE fact_records "+verb+" TRIGGER "+trigger)
		}
	}
	family := "fact_domain_family($4)"
	if nullFamily {
		family = "NULL"
	}
	insert := `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, source_uri, source_record_id,
    observed_at, ingested_at, is_tombstone, payload
) VALUES (
    $1, $2, $3, $4, ` + family + `, $1,
    '1.0.0', 'reducer', 7, 'observed',
    'git', $1, 'https://example.com/' || $1, NULL,
    '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z', FALSE, $5::jsonb
)`
	alter("DISABLE")
	for _, row := range []struct{ id, scope, generation, kind, payload string }{
		{stopWriteFindingRow, stopWriteScopeC, stopWriteGenerationC, "reducer_supply_chain_impact_finding", `{"cve_id":"CVE-2026-12940"}`},
		{stopWriteV2Row, stopWriteScopeA, stopWriteGenerationA, "reducer_container_image_identity", `{"identity_format":"image_ref_v2","image_ref":"registry.example.com/team/api:prod"}`},
		{stopWriteLegacyRow, stopWriteScopeB, stopWriteGenerationB, "reducer_container_image_identity", `{"image_ref":"registry.example.com/team/api:prod","outcome":"tag_resolved"}`},
		{stopWriteControlRow, stopWriteScopeC, stopWriteGenerationC, "reducer_container_image_identity", `{"image_ref":"registry.example.com/team/api:dev","outcome":"tag_resolved"}`},
		{stopWritePlainRow, stopWriteScopeC, stopWriteGenerationC, "code_function_source", `{"name":"main"}`},
		{stopWriteManifestRow, stopWriteScopeC, stopWriteGenerationC, "content_entity", `{"entity_type":"Variable","config_kind":"dependency","name":"left-pad"}`},
		{stopWriteRegistryRow, stopWriteScopeC, stopWriteGenerationC, "package_registry.package", `{"ecosystem":"npm","name":"left-pad"}`},
	} {
		mustExecStopWrite(t, ctx, db, "seed historical row "+row.id, insert, row.id, row.scope, row.generation, row.kind, row.payload)
	}
	alter("ENABLE")
	var enabled int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM pg_trigger
WHERE tgrelid = 'fact_records'::regclass AND tgname = ANY($1) AND tgenabled = 'O'`, stopWriteGuardedTriggers).Scan(&enabled); err != nil || enabled != len(stopWriteGuardedTriggers) {
		t.Fatalf("enabled stop-write triggers = (%d, %v), want (%d, nil)", enabled, err, len(stopWriteGuardedTriggers))
	}
}

// stopWriteAttempt is the outcome of one rolled-back write: the write error
// (nil on success) and the advisory locks the backend held after it.
type stopWriteAttempt struct {
	err   error
	locks int
}

// execStopWriteRolledBack runs one write in its own transaction at the given
// isolation and always rolls it back, so seeded rows stay as they are. The
// returned error is a probe failure, never the write's own outcome.
func execStopWriteRolledBack(ctx context.Context, db *sql.DB, isolation sql.IsolationLevel, query string, args ...any) (stopWriteAttempt, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: isolation})
	if err != nil {
		return stopWriteAttempt{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, writeErr := tx.ExecContext(ctx, query, args...); writeErr != nil {
		return stopWriteAttempt{err: writeErr}, nil
	}
	var locks int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND pid = pg_backend_pid()`).Scan(&locks); err != nil {
		return stopWriteAttempt{}, err
	}
	return stopWriteAttempt{locks: locks}, nil
}

// mustAttemptStopWrite is execStopWriteRolledBack that fails the test on a
// probe failure.
func mustAttemptStopWrite(t *testing.T, ctx context.Context, db *sql.DB, desc string, isolation sql.IsolationLevel, query string, args ...any) stopWriteAttempt {
	t.Helper()
	attempt, err := execStopWriteRolledBack(ctx, db, isolation, query, args...)
	if err != nil {
		t.Fatalf("probe %s: %v", desc, err)
	}
	return attempt
}

// requireStopWriteRejected requires err to be the shipped raise: SQLSTATE,
// message, and (when set) the constraint and table diagnostics.
func requireStopWriteRejected(t *testing.T, desc string, err error, code, message, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s error = %v, want *pgconn.PgError %s %q", desc, err, code, message)
	}
	if pgErr.Code != code || pgErr.Message != message {
		t.Fatalf("%s error = %s %q, want %s %q", desc, pgErr.Code, pgErr.Message, code, message)
	}
	if constraint != "" && (pgErr.ConstraintName != constraint || pgErr.TableName != "fact_records") {
		t.Fatalf("%s diagnostics = constraint %q table %q, want %q on fact_records", desc, pgErr.ConstraintName, pgErr.TableName, constraint)
	}
}

// stopWriteColumn is one fact_records column with an expression that changes
// its value, read from the catalog so a future column cannot be skipped.
type stopWriteColumn struct {
	name   string
	change string
}

func readStopWriteColumns(t *testing.T, ctx context.Context, db *sql.DB) []stopWriteColumn {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT attname, format_type(atttypid, atttypmod)
FROM pg_attribute
WHERE attrelid = 'fact_records'::regclass AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`)
	if err != nil {
		t.Fatalf("read fact_records columns: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []stopWriteColumn
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatalf("scan fact_records column: %v", err)
		}
		ident := quoteSQLIdentifier(name)
		change := map[string]string{
			"text":                     "COALESCE(" + ident + ", '') || '-12940'",
			"bigint":                   ident + " + 1",
			"boolean":                  "NOT " + ident,
			"timestamp with time zone": ident + " + interval '1 second'",
			"jsonb":                    ident + ` || '{"eshu_12940":true}'::jsonb`,
		}[typ]
		if change == "" {
			t.Fatalf("fact_records column %s has type %s with no change expression: extend the #12940 proof", name, typ)
		}
		columns = append(columns, stopWriteColumn{name: name, change: change})
	}
	if err := rows.Err(); err != nil || len(columns) != 18 {
		t.Fatalf("fact_records columns = (%d, %v), want (18, nil)", len(columns), err)
	}
	return columns
}

// requireStopWriteFunctionsCoverColumnsFor reads each named function's body
// and requires a NEW.c IS NOT DISTINCT FROM OLD.c comparison for every
// catalog column but domain_family, so a later column fails this proof.
func requireStopWriteFunctionsCoverColumnsFor(t *testing.T, ctx context.Context, db *sql.DB, columns []stopWriteColumn, functions []string) {
	t.Helper()
	for _, function := range functions {
		var body string
		if err := db.QueryRowContext(ctx, `SELECT pg_get_functiondef(to_regprocedure(format('%I.%I()', current_schema(), $1::text)))`, function).Scan(&body); err != nil {
			t.Fatalf("read %s() definition: %v", function, err)
		}
		for _, column := range columns {
			if column.name == "domain_family" {
				continue
			}
			want := fmt.Sprintf("NEW.%s IS NOT DISTINCT FROM OLD.%s", column.name, column.name)
			if !strings.Contains(body, want) {
				t.Fatalf("%s() lacks %q: the backfill guard would let that column change", function, want)
			}
		}
	}
}

// stopWriteDirtyTables are the read-model fences the 338 and 139 functions
// write; a row in either fails its readers closed.
var stopWriteDirtyTables = []string{
	"supply_chain_impact_finding_supports_dirty",
	"package_manifest_consumption_key_dirty_scopes",
}

// clearStopWriteDirtyMarks empties both fences (the seed's AFTER INSERT
// triggers mark them) and requires them empty.
func clearStopWriteDirtyMarks(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, table := range stopWriteDirtyTables {
		mustExecStopWrite(t, ctx, db, "clear "+table, "DELETE FROM "+table)
	}
	requireStopWriteDirtyMarks(t, ctx, db, "after clearing the seed marks", 0, 0)
}

// stopWriteRowQuerier is a *sql.DB or *sql.Tx.
type stopWriteRowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func countStopWriteDirtyMarks(ctx context.Context, q stopWriteRowQuerier) (supports, manifest int, err error) {
	err = q.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM supply_chain_impact_finding_supports_dirty), (SELECT count(*) FROM package_manifest_consumption_key_dirty_scopes)`).Scan(&supports, &manifest)
	return supports, manifest, err
}

func requireStopWriteDirtyMarks(t *testing.T, ctx context.Context, db *sql.DB, desc string, supports, manifest int) {
	t.Helper()
	gotSupports, gotManifest, err := countStopWriteDirtyMarks(ctx, db)
	if err != nil || gotSupports != supports || gotManifest != manifest {
		t.Fatalf("dirty marks %s = (supports %d, manifest %d, err %v), want (%d, %d)", desc, gotSupports, gotManifest, err, supports, manifest)
	}
}

// probeStopWriteDirtyMarks runs one write in a rolled-back transaction and
// returns the dirty marks it left. disableFindingStop turns off 358's BEFORE
// trigger inside the transaction, so a finding row reaches 338's AFTER
// trigger: the state a guard on 358 alone would leave.
func probeStopWriteDirtyMarks(t *testing.T, ctx context.Context, db *sql.DB, desc string, disableFindingStop bool, query string, args ...any) (supports, manifest int) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin %s: %v", desc, err)
	}
	defer func() { _ = tx.Rollback() }()
	if disableFindingStop {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE fact_records DISABLE TRIGGER fact_records_reject_supply_chain_impact_finding`); err != nil {
			t.Fatalf("disable 358 trigger for %s: %v", desc, err)
		}
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("%s: %v", desc, err)
	}
	supports, manifest, err = countStopWriteDirtyMarks(ctx, tx)
	if err != nil {
		t.Fatalf("count dirty marks after %s: %v", desc, err)
	}
	return supports, manifest
}

// requireStopWriteTriggerFunctions reads the functions every non-internal
// fact_records row trigger runs from pg_trigger and requires exactly want.
func requireStopWriteTriggerFunctions(t *testing.T, ctx context.Context, db *sql.DB, want []string) {
	t.Helper()
	var got string
	if err := db.QueryRowContext(ctx, `
SELECT COALESCE(string_agg(DISTINCT p.proname::text, ',' ORDER BY p.proname::text), '')
FROM pg_trigger AS tg
JOIN pg_proc AS p ON p.oid = tg.tgfoid
WHERE tg.tgrelid = 'fact_records'::regclass AND NOT tg.tgisinternal`).Scan(&got); err != nil {
		t.Fatalf("read fact_records trigger functions: %v", err)
	}
	if got != strings.Join(want, ",") {
		t.Fatalf("fact_records trigger functions = %v, want %v", got, want)
	}
}

// readStopWriteFunctionAttributes snapshots each replaced function's
// security, settings, ACL, owner, and schema, which 523b must keep.
func readStopWriteFunctionAttributes(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var snapshot string
	if err := db.QueryRowContext(ctx, `
SELECT jsonb_object_agg(p.proname, jsonb_build_object(
    'prosecdef', p.prosecdef, 'proconfig', p.proconfig, 'proacl', p.proacl::text[],
    'proowner', p.proowner::regrole::text, 'pronamespace', p.pronamespace::regnamespace::text))::text
FROM pg_proc AS p
WHERE p.pronamespace = current_schema()::regnamespace AND p.proname = ANY($1)`, stopWriteFunctionNames).Scan(&snapshot); err != nil {
		t.Fatalf("read stop-write function attributes: %v", err)
	}
	return snapshot
}

// requireStopWriteFunctionHardeningFor pins the named functions' shipped
// attributes: 338's runs as owner with pinned search_path and no PUBLIC
// execute; 139's runs as caller with no pinned settings. The post-543
// test passes stopWriteManifestFunction alone.
func requireStopWriteFunctionHardeningFor(t *testing.T, ctx context.Context, db *sql.DB, functions []string) {
	t.Helper()
	want := make(map[string]bool, len(functions))
	for _, fn := range functions {
		want[fn] = true
	}
	for _, c := range []struct {
		function       string
		definer        bool
		config         string
		publicExecutes bool
	}{
		{stopWriteSupportsFunction, true, "search_path=pg_catalog, %s, pg_temp", false},
		{stopWriteManifestFunction, false, "", true},
	} {
		if !want[c.function] {
			continue
		}
		var definer, publicExecutes bool
		var config, schema string
		if err := db.QueryRowContext(ctx, `
SELECT p.prosecdef, COALESCE(array_to_string(p.proconfig, ';'), ''), has_function_privilege('public', p.oid, 'EXECUTE'), quote_ident(current_schema())
FROM pg_proc AS p
WHERE p.oid = to_regprocedure(format('%I.%I()', current_schema(), $1::text))`, c.function).Scan(&definer, &config, &publicExecutes, &schema); err != nil {
			t.Fatalf("read %s() hardening: %v", c.function, err)
		}
		wantConfig := c.config
		if wantConfig != "" {
			wantConfig = fmt.Sprintf(wantConfig, schema)
		}
		if definer != c.definer || config != wantConfig || publicExecutes != c.publicExecutes {
			t.Fatalf("%s() = (security definer %t, config %q, PUBLIC execute %t), want (%t, %q, %t)",
				c.function, definer, config, publicExecutes, c.definer, wantConfig, c.publicExecutes)
		}
	}
}
