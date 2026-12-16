// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const containerImageIdentityRowGuardScopeID = "repository:5854-row-guard"

const containerImageIdentityRowGuardGenerationID = "generation:5854-row-guard"

// TestContainerImageIdentityCutoverRowGuardLive proves migration 513
// (#11944 Stage 2B Pre-PR4) on live PostgreSQL: after a full bootstrap no
// transition-table trigger remains on fact_records, the single FOR EACH
// ROW guard keeps exact 088 cutover parity, the guard attaches to a
// PARTITION BY LIST parent and enforces 55000 through it, and replaying 513
// plus a full bootstrap converges with zero error.
func TestContainerImageIdentityCutoverRowGuardLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN (or ESHU_POSTGRES_DSN) to run the identity cutover row-guard proof")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	schema := fmt.Sprintf("eshu_5854_identity_rowguard_%d", time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	// Pin pg_trgm to public before creating the schema (#9572): the
	// bootstrap's unqualified CREATE EXTENSION would otherwise install the
	// opclass into this private schema, hiding it from sibling schemas on
	// the same shared proof database.
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create isolated row-guard schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(
			cleanupCtx,
			"DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE",
		); err != nil {
			t.Errorf("drop isolated row-guard schema: %v", err)
		}
	})

	schemaDB := openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, schema),
	)
	exec := SQLDB{DB: schemaDB}
	if err := ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("apply full bootstrap with migration 513: %v", err)
	}

	assertRowGuardTransitionTablesAbsent(t, ctx, schemaDB)
	assertRowGuardObjectsConverged(t, ctx, schemaDB)
	seedRowGuardCutoverProof(t, ctx, schemaDB)
	proveRowGuardParityMatrix(t, ctx, schemaDB)
	proveRowGuardPartitionedParent(t, ctx, schemaDB)
	proveRowGuardReplay(t, ctx, exec, schemaDB)
}

func assertRowGuardTransitionTablesAbsent(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var residual int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_trigger
WHERE tgrelid = 'fact_records'::regclass
  AND NOT tgisinternal
  AND (tgnewtable IS NOT NULL OR tgoldtable IS NOT NULL)
`).Scan(&residual); err != nil {
		t.Fatalf("count fact_records transition-table triggers: %v", err)
	}
	if residual != 0 {
		var names string
		if err := db.QueryRowContext(ctx, `
SELECT coalesce(string_agg(tgname, ',' ORDER BY tgname), '')
FROM pg_trigger
WHERE tgrelid = 'fact_records'::regclass
  AND NOT tgisinternal
  AND (tgnewtable IS NOT NULL OR tgoldtable IS NOT NULL)
`).Scan(&names); err != nil {
			t.Fatalf("list fact_records transition-table triggers: %v", err)
		}
		t.Fatalf("fact_records keeps %d transition-table triggers (%s), want none after migration 513", residual, names)
	}
}

func assertRowGuardObjectsConverged(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var (
		rowFunctionExists     bool
		statementFunctionGone bool
		rowTriggerExists      bool
		insertStatementGone   bool
		updateStatementGone   bool
	)
	if err := db.QueryRowContext(ctx, `
SELECT
    to_regprocedure(
        format('%I.guard_legacy_container_image_identity_row()', current_schema())
    ) IS NOT NULL,
    to_regprocedure(
        format('%I.guard_legacy_container_image_identity_statement()', current_schema())
    ) IS NULL,
    EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = to_regclass(
                format('%I.fact_records', current_schema())
              )
          AND tgname =
              'fact_records_legacy_container_image_identity_cutover_guard_row'
          AND NOT tgisinternal
    ),
    NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = to_regclass(
                format('%I.fact_records', current_schema())
              )
          AND tgname =
              'fact_records_legacy_container_image_identity_cutover_guard_insert_statement'
          AND NOT tgisinternal
    ),
    NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = to_regclass(
                format('%I.fact_records', current_schema())
              )
          AND tgname =
              'fact_records_legacy_container_image_identity_cutover_guard_update_statement'
          AND NOT tgisinternal
    )
`).Scan(
		&rowFunctionExists,
		&statementFunctionGone,
		&rowTriggerExists,
		&insertStatementGone,
		&updateStatementGone,
	); err != nil {
		t.Fatalf("read row-guard convergence state: %v", err)
	}
	if !rowFunctionExists || !statementFunctionGone || !rowTriggerExists || !insertStatementGone || !updateStatementGone {
		t.Fatalf(
			"row-guard convergence = row_function %t statement_function_gone %t row_trigger %t insert_gone %t update_gone %t, want all true",
			rowFunctionExists,
			statementFunctionGone,
			rowTriggerExists,
			insertStatementGone,
			updateStatementGone,
		)
	}
}

func seedRowGuardCutoverProof(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	const (
		scopeID      = containerImageIdentityRowGuardScopeID
		generationID = containerImageIdentityRowGuardGenerationID
	)
	seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generationID)
	seedContainerImageIdentityAckWorkItem(
		t,
		ctx,
		db,
		"work-5854-row-guard",
		scopeID,
		generationID,
		"reducer-5854-row-guard",
		time.Date(2026, time.December, 16, 12, 10, 0, 0, time.UTC),
		time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC),
	)
	insertRowGuardFact := func(factID, factKind, payload string, tombstone bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    collector_kind, source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload
) VALUES (
    $1, $2, $3, $4, $1,
    'reducer', 'git', $1,
    '2026-12-16T12:00:00Z', '2026-12-16T12:00:00Z',
    $5, $6::jsonb
)`, factID, scopeID, generationID, factKind, tombstone, payload); err != nil {
			t.Fatalf("seed pre-cutover row-guard fact %s: %v", factID, err)
		}
	}
	// Pre-cutover legacy and v2 rows: both must insert cleanly, and the
	// legacy row stays addressable for the post-cutover UPDATE cases.
	insertRowGuardFact(
		"row-guard-legacy:tag",
		"reducer_container_image_identity",
		`{"image_ref":"registry.example.com/team/api:prod","outcome":"tag_resolved"}`,
		false,
	)
	insertRowGuardFact(
		"row-guard-v2:prod",
		"reducer_container_image_identity",
		`{"identity_format":"image_ref_v2","image_ref":"registry.example.com/team/api:prod"}`,
		false,
	)
	// Dedicated pre-cutover legacy row for the post-cutover DELETE case:
	// it is never converted to v2, so the delete genuinely removes a
	// legacy-payload row.
	insertRowGuardFact(
		"row-guard-legacy:delete",
		"reducer_container_image_identity",
		`{"image_ref":"registry.example.com/team/api:stale","outcome":"tag_resolved"}`,
		false,
	)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin row-guard cutover transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
WITH locked AS MATERIALIZED (
    SELECT pg_advisory_xact_lock(
        hashtextextended($1 || E'\x1f' || $2, 5854)
    )
)
INSERT INTO container_image_identity_cutovers (
    scope_id,
    generation_id,
    activated_by_work_item_id,
    activated_by_claim_epoch
)
SELECT
    $1,
    $2,
    work_item.work_item_id,
    work_item.container_image_identity_claim_epoch
FROM locked
JOIN fact_work_items AS work_item
  ON work_item.scope_id = $1
 AND work_item.generation_id = $2
 AND work_item.stage = 'reducer'
 AND work_item.domain = 'container_image_identity'
ON CONFLICT (scope_id, generation_id) DO NOTHING
`, scopeID, generationID); err != nil {
		t.Fatalf("insert row-guard cutover marker: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit row-guard cutover transaction: %v", err)
	}
}

// expectRowGuardWrite runs one fact_records write and requires either a
// clean success or the named SQLSTATE.
func expectRowGuardWrite(t *testing.T, ctx context.Context, db *sql.DB, desc, sqlState, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(ctx, query, args...)
	if sqlState == "" {
		if err != nil {
			t.Fatalf("%s error = %v, want success", desc, err)
		}
		return
	}
	var state interface{ SQLState() string }
	if !errors.As(err, &state) || state.SQLState() != sqlState {
		t.Fatalf("%s error = %v, want SQLSTATE %s", desc, err, sqlState)
	}
}

func proveRowGuardParityMatrix(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	const (
		scopeID      = containerImageIdentityRowGuardScopeID
		generationID = containerImageIdentityRowGuardGenerationID
	)
	insert := `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    collector_kind, source_system, source_fact_key, observed_at, ingested_at,
    is_tombstone, payload
) VALUES (
    $1, $2, $3, $4, $1,
    'reducer', 'git', $1,
    '2026-12-16T12:01:00Z', '2026-12-16T12:01:00Z',
    $5, $6::jsonb
)`
	legacyPayload := `{"image_ref":"registry.example.com/team/api:prod","outcome":"tag_resolved"}`
	legacyV1Payload := `{"identity_format":"tag_v1","image_ref":"registry.example.com/team/api:prod"}`
	v2Payload := `{"identity_format":"image_ref_v2","image_ref":"registry.example.com/team/api:prod"}`

	// Post-cutover legacy writes fail closed with 55000, exactly as 088 did:
	// missing identity_format, an explicit non-v2 format, a legacy
	// tombstone, and an UPDATE that keeps a pre-cutover legacy row legacy.
	expectRowGuardWrite(t, ctx, db,
		"post-cutover legacy insert", "55000", insert,
		"row-guard-legacy:post", scopeID, generationID,
		"reducer_container_image_identity", false, legacyPayload)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover tag_v1 insert", "55000", insert,
		"row-guard-legacy:v1", scopeID, generationID,
		"reducer_container_image_identity", false, legacyV1Payload)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover legacy tombstone insert", "55000", insert,
		"row-guard-legacy:tomb", scopeID, generationID,
		"reducer_container_image_identity", true, legacyPayload)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover legacy touch update", "55000", `
UPDATE fact_records SET observed_at = '2026-12-16T12:02:00Z'
WHERE fact_id = 'row-guard-legacy:tag'`,
	)

	// Non-legacy writes sail through the WHEN clause without entering
	// PL/pgSQL: v2 rows, a legacy-to-v2 conversion (088 read only NEW, so
	// this passed there too), other fact kinds, tombstones of non-legacy
	// rows, and DELETEs (never guarded, before or after).
	expectRowGuardWrite(t, ctx, db,
		"post-cutover v2 insert", "", insert,
		"row-guard-v2:post", scopeID, generationID,
		"reducer_container_image_identity", false, v2Payload)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover v2 touch update", "", `
UPDATE fact_records SET observed_at = '2026-12-16T12:02:00Z'
WHERE fact_id = 'row-guard-v2:prod'`,
	)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover legacy-to-v2 conversion", "", `
UPDATE fact_records SET payload = $1::jsonb
WHERE fact_id = 'row-guard-legacy:tag'`,
		v2Payload)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover file insert", "", insert,
		"row-guard-file:1", scopeID, generationID,
		"file", false, `{"path":"main.go"}`)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover suppression insert", "", insert,
		"row-guard-suppression:1", scopeID, generationID,
		"vulnerability.suppression", false, `{"suppression_id":"sup-1"}`)
	expectRowGuardWrite(t, ctx, db,
		"post-cutover v2 tombstone insert", "", insert,
		"row-guard-v2:tomb", scopeID, generationID,
		"reducer_container_image_identity", true, v2Payload)
	// Deletes the dedicated un-converted legacy row seeded above: the
	// guard never fires on DELETE (matching 088), and the removed row
	// still carries a legacy payload. The payload check pins the case:
	// it fails if the seed row is ever converted to v2 first.
	var deleteTargetFormat sql.NullString
	if err := db.QueryRowContext(ctx, `
SELECT payload->>'identity_format'
FROM fact_records
WHERE fact_id = 'row-guard-legacy:delete'`,
	).Scan(&deleteTargetFormat); err != nil {
		t.Fatalf("read post-cutover legacy delete target payload: %v", err)
	}
	if deleteTargetFormat.Valid && deleteTargetFormat.String != "" {
		t.Fatalf(
			"post-cutover legacy delete target carries identity_format %q, want a legacy payload",
			deleteTargetFormat.String,
		)
	}
	expectRowGuardWrite(t, ctx, db,
		"post-cutover legacy delete", "", `
DELETE FROM fact_records WHERE fact_id = 'row-guard-legacy:delete'`,
	)
}

func proveRowGuardPartitionedParent(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	const (
		scopeID      = containerImageIdentityRowGuardScopeID
		generationID = containerImageIdentityRowGuardGenerationID
	)
	if _, err := db.ExecContext(ctx, `
CREATE TABLE row_guard_partitioned_parent (
    fact_id TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    domain_family TEXT NOT NULL,
    PRIMARY KEY (domain_family, fact_id)
) PARTITION BY LIST (domain_family)
`); err != nil {
		t.Fatalf("create partitioned row-guard parent: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
CREATE TABLE row_guard_partitioned_code
PARTITION OF row_guard_partitioned_parent
FOR VALUES IN ('code')
`); err != nil {
		t.Fatalf("create partitioned row-guard leaf: %v", err)
	}
	// The exact 513 row trigger attaches to the partitioned parent: the
	// CREATE itself is the compatibility proof (a transition-table trigger
	// cannot be expressed here at all), and the writes below prove it
	// enforces 55000 through the parent while letting v2 rows pass.
	if _, err := db.ExecContext(ctx, `
CREATE TRIGGER row_guard_partitioned_probe
AFTER INSERT OR UPDATE ON row_guard_partitioned_parent
FOR EACH ROW
WHEN (
    NEW.fact_kind = 'reducer_container_image_identity'
    AND COALESCE(NEW.payload->>'identity_format', '') <> 'image_ref_v2'
)
EXECUTE FUNCTION guard_legacy_container_image_identity_row()
`); err != nil {
		t.Fatalf("attach row guard to partitioned parent: %v", err)
	}
	var transitionTables int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_trigger
WHERE tgrelid = 'row_guard_partitioned_parent'::regclass
  AND NOT tgisinternal
  AND (tgnewtable IS NOT NULL OR tgoldtable IS NOT NULL)
`).Scan(&transitionTables); err != nil {
		t.Fatalf("count partitioned parent transition tables: %v", err)
	}
	if transitionTables != 0 {
		t.Fatalf("partitioned parent keeps %d transition-table triggers, want none", transitionTables)
	}
	insert := `
INSERT INTO row_guard_partitioned_parent (
    fact_id, scope_id, generation_id, fact_kind, domain_family, payload
) VALUES ($1, $2, $3, 'reducer_container_image_identity', 'code', $4::jsonb)`
	expectRowGuardWrite(t, ctx, db,
		"partitioned parent legacy insert", "55000", insert,
		"row-guard-part:legacy", scopeID, generationID,
		`{"image_ref":"registry.example.com/team/api:prod"}`)
	expectRowGuardWrite(t, ctx, db,
		"partitioned parent v2 insert", "", insert,
		"row-guard-part:v2", scopeID, generationID,
		`{"identity_format":"image_ref_v2","image_ref":"registry.example.com/team/api:prod"}`)
	expectRowGuardWrite(t, ctx, db,
		"partitioned parent v2-to-legacy update", "55000", `
UPDATE row_guard_partitioned_parent
SET payload = '{"identity_format":"tag_v1"}'::jsonb
WHERE fact_id = 'row-guard-part:v2' AND domain_family = 'code'`,
	)
	var routed int
	if err := db.QueryRowContext(ctx, `
SELECT count(*)
FROM row_guard_partitioned_code
WHERE fact_id = 'row-guard-part:v2'
`).Scan(&routed); err != nil {
		t.Fatalf("count rows routed to the code leaf: %v", err)
	}
	if routed != 1 {
		t.Fatalf("code leaf holds %d v2 rows, want 1 routed through the parent", routed)
	}
}

func proveRowGuardReplay(t *testing.T, ctx context.Context, exec SQLDB, db *sql.DB) {
	t.Helper()
	var guard Definition
	for _, definition := range BootstrapDefinitions() {
		if definition.Name == "fact_records_container_image_identity_row_guard" {
			guard = definition
			break
		}
	}
	if guard.Name == "" {
		t.Fatal("migration 513 is missing from BootstrapDefinitions()")
	}
	// Tracked bootstrap skips recorded migrations, so clear 513's receipt
	// to force re-execution -- the same recovery mechanism the 088
	// rerun proof uses -- then prove the replay converges.
	if _, err := db.ExecContext(
		ctx,
		`DELETE FROM eshu_schema_migrations WHERE path = $1`,
		guard.Path,
	); err != nil {
		t.Fatalf("clear 513 tracking for replay: %v", err)
	}
	if err := ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("re-apply migration 513: %v", err)
	}
	assertRowGuardObjectsConverged(t, ctx, db)
	if err := ApplyBootstrap(ctx, exec); err != nil {
		t.Fatalf("full bootstrap after 513 replay: %v", err)
	}
	assertRowGuardObjectsConverged(t, ctx, db)
}
