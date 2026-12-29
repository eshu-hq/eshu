// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920 Wave 47B-1 disposable PostgreSQL 18.7 proof on the full post-524 bootstrap: migration 530 prunes container_image_identity_current_supports fact_records execution from 8 leaves to fact_records_reducer_derived only with EXCEPT ALL 0/0 parity against the unpruned 478 twin, security_invoker preserved, and a role without SELECT (domain_family) failing closed with 42501; migration 531 leaves every #11944 cutover scaffolding object absent after full bootstrap and reaps recreated populated leftovers idempotently while partitioned fact_records stays live
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// cutoverCleanup531SQL is the frozen pre-squash 531 scaffolding-drop
// DDL, re-applied verbatim below (Wave 2A folded 531 into the baseline
// final catalog, where the scaffolding never exists).
const cutoverCleanup531SQL = `DO $partition_cutover_cleanup$
DECLARE
    v_live_oid OID;
BEGIN
    v_live_oid := to_regclass(format('%I.fact_records', current_schema()));
    IF v_live_oid IS NULL THEN
        RAISE EXCEPTION 'fact_records partition cutover cleanup refused: %.fact_records is absent (apply the fact_records migrations first)', current_schema();
    END IF;
    IF (SELECT relkind FROM pg_class WHERE oid = v_live_oid) <> 'p' THEN
        RAISE EXCEPTION 'fact_records partition cutover cleanup refused: %.fact_records is not partitioned yet (apply migration 524 first)', current_schema();
    END IF;

    -- Guarded DROP TRIGGER: probe first so a post-cutover re-apply takes
    -- zero lock on live fact_records (524 already dropped the trigger).
    IF EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = v_live_oid
          AND tgname = 'fact_records_partition_delta_capture_trg'
          AND NOT tgisinternal
    ) THEN
        EXECUTE format('DROP TRIGGER fact_records_partition_delta_capture_trg ON %I.fact_records', current_schema());
    END IF;

    -- The SECURITY DEFINER capture function lives in the schema that ran
    -- 517, which is this migration's current schema.
    EXECUTE format('DROP FUNCTION IF EXISTS %I.fact_records_capture_partition_delta() CASCADE', current_schema());

    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_delta CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_backfill_progress CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_backfill_markers CASCADE', current_schema());

    -- Isolated-schema leftovers: after a completed 524 the shadow parent
    -- was renamed to fact_records and the rollback heap was dropped (fresh)
    -- or kept as fact_records_cutover_old (populated); dropping the
    -- partitioned shadow parent also drops its leaves. Every DROP TABLE is
    -- qualified with current_schema() so search_path = '<iso>, public' can
    -- never fall through and reap public's cutover tables.
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_shadow CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_cutover_old CASCADE', current_schema());

    -- Public path only: the staging and rollback schemas are global and
    -- were only created when 517/524 ran against public.
    IF current_schema() = 'public' THEN
        DROP SCHEMA IF EXISTS eshu_partition_cutover_old CASCADE;
        DROP SCHEMA IF EXISTS eshu_partition_stage CASCADE;
    END IF;
END;
$partition_cutover_cleanup$;`

// cutoverCleanup478SQL is the frozen pre-squash 478 unpruned view DDL;
// the twin derivation below renames its view from these verbatim bytes.
const cutoverCleanup478SQL = `CREATE OR REPLACE VIEW container_image_identity_current_supports
WITH (security_invoker = true)
AS
SELECT
    'reducer_container_image_identity:' ||
        encode(sha256(convert_to(
            '{"fact_type":"reducer_container_image_identity","identity":{"digest":' ||
            to_json(support.digest)::TEXT || '}}', 'UTF8'
        )), 'hex') AS identity_id,
    'canonical:container_image_identity:' || support.digest AS canonical_id,
    support.set_id,
    support.digest,
    support.support_id,
    support.image_ref,
    support.repository_id,
    support.outcome,
    support.identity_strength,
    support.source_revision,
    support.source_revision_provenance,
    support.reason,
    support.canonical_writes,
    support.source_repository_ids,
    support.build_provenance_repository_ids,
    support.base_image_for_repository_ids,
    support.workload_ids,
    support.service_ids,
    support.source_layers,
    support.evidence_fact_ids,
    support.missing_evidence,
    state.scope_id,
    state.active_generation_id AS generation_id,
    state.activation_epoch,
    state.published_claim_epoch,
    state.source_system,
    state.collector_kind,
    state.source_confidence,
    state.source_fact_key,
    state.cause,
    state.observed_at,
    state.ingested_at,
    state.fencing_token
FROM container_image_identity_scope_state AS state
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.active_generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = state.scope_id
 AND generation.generation_id = state.active_generation_id
 AND generation.status = 'active'
JOIN container_image_identity_supports AS support
  ON support.set_id = state.active_set_id
UNION ALL
SELECT
    'reducer_container_image_identity:' ||
        encode(sha256(convert_to(
            '{"fact_type":"reducer_container_image_identity","identity":{"digest":' ||
            to_json(fact.payload->>'digest')::TEXT || '}}', 'UTF8'
        )), 'hex') AS identity_id,
    'canonical:container_image_identity:' || (fact.payload->>'digest') AS canonical_id,
    NULL::BYTEA AS set_id,
    fact.payload->>'digest' AS digest,
    sha256(convert_to(fact.fact_id, 'UTF8')) AS support_id,
    COALESCE(fact.payload->>'image_ref', '') AS image_ref,
    COALESCE(fact.payload->>'repository_id', '') AS repository_id,
    COALESCE(fact.payload->>'outcome', '') AS outcome,
    COALESCE(fact.payload->>'identity_strength', '') AS identity_strength,
    COALESCE(fact.payload->>'source_revision', '') AS source_revision,
    COALESCE(fact.payload->>'source_revision_provenance', '') AS source_revision_provenance,
    COALESCE(fact.payload->>'reason', '') AS reason,
    GREATEST(COALESCE((fact.payload->>'canonical_writes')::INTEGER, 0), 0) AS canonical_writes,
    CASE WHEN jsonb_typeof(fact.payload->'source_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'source_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'build_provenance_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'build_provenance_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'base_image_for_repository_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'base_image_for_repository_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'workload_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'workload_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'service_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'service_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'source_layers') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'source_layers')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'evidence_fact_ids') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'evidence_fact_ids')) ELSE '{}'::TEXT[] END,
    CASE WHEN jsonb_typeof(fact.payload->'missing_evidence') = 'array' THEN ARRAY(SELECT jsonb_array_elements_text(fact.payload->'missing_evidence')) ELSE '{}'::TEXT[] END,
    state.scope_id,
    state.active_generation_id AS generation_id,
    state.activation_epoch,
    state.published_claim_epoch,
    fact.source_system,
    fact.collector_kind,
    fact.source_confidence,
    fact.source_fact_key,
    COALESCE(fact.payload->>'cause', '') AS cause,
    fact.observed_at,
    fact.ingested_at,
    fact.fencing_token
FROM (
    WITH legacy_facts AS MATERIALIZED (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.source_system,
            fact.collector_kind,
            fact.source_confidence,
            fact.source_fact_key,
            fact.observed_at,
            fact.ingested_at,
            fact.fencing_token,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'reducer_container_image_identity'
          AND NOT fact.is_tombstone
          AND COALESCE(fact.payload->>'digest', '') <> ''
    )
    SELECT * FROM legacy_facts
) AS fact
JOIN container_image_identity_scope_state AS state
  ON state.scope_id = fact.scope_id
 AND state.active_generation_id = fact.generation_id
 AND state.active_set_id IS NULL
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.active_generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = state.scope_id
 AND generation.generation_id = state.active_generation_id
 AND generation.status = 'active';`

// cutoverCleanupPlanNode is the subset of an EXPLAIN (FORMAT JSON) plan node
// the pruning proof reads: relation name and executed loops.
type cutoverCleanupPlanNode struct {
	RelationName string                   `json:"Relation Name"`
	ActualLoops  float64                  `json:"Actual Loops"`
	Plans        []cutoverCleanupPlanNode `json:"Plans"`
}

// cutoverCleanupPlanDoc wraps one EXPLAIN (FORMAT JSON) document.
type cutoverCleanupPlanDoc struct {
	Plan cutoverCleanupPlanNode `json:"Plan"`
}

// openCutoverCleanupDB bootstraps a disposable public database with the full
// ordered definition set, so migrations 530 and 531 run in true order after
// the 524 partition cutover.
func openCutoverCleanupDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	db := openDisposablePublicBootstrapDB(t, dsn,
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		"set ESHU_POSTGRES_TEST_DSN to run the #12920 view-pruning and cutover-cleanup proof",
		func(applyCtx context.Context, database *sql.DB) error {
			return ApplyBootstrapWithoutContentSearchIndexes(applyCtx, SQLDB{DB: database})
		})
	db.SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

// TestContainerImageIdentityCurrentSupportsDomainFamilyPruningLive proves
// migration 530: the legacy arm of container_image_identity_current_supports
// prunes fact_records to the single reducer_derived leaf, returns rows
// identical to the unpruned 478 definition, keeps security_invoker, and
// fails closed for a caller without SELECT (domain_family).
func TestContainerImageIdentityCurrentSupportsDomainFamilyPruningLive(t *testing.T) {
	ctx, db := openCutoverCleanupDB(t)
	seedCutoverCleanupCorpus(t, ctx, db)

	leaves := executedFactRecordLeaves(t, ctx, db,
		`SELECT count(*) FROM container_image_identity_current_supports`)
	if len(leaves) != 1 || leaves[0] != "fact_records_reducer_derived" {
		t.Fatalf("executed fact_records leaves = %v, want [fact_records_reducer_derived] only (8 -> 1 pruning)", leaves)
	}

	assertViewMatchesUnpruned478(t, ctx, db)
	assertSecurityInvokerPreserved(t, ctx, db)
	assertDomainFamilyColumnGrantGate(t, ctx, db)
}

// TestFactRecordsPartitionCutoverScaffoldingDroppedLive proves migration
// 531: after full bootstrap the cutover side tables, delta function and
// trigger, shadow parent, rollback heap, and both staging schemas are gone,
// while the partitioned fact_records parent with its 8 leaves stays live.
// It also proves recreated populated leftovers (including the active delta
// trigger and function plus a partitioned shadow parent with leaves) are
// reaped idempotently, pre-cutover schemas fail closed, and an isolated
// schema running with search_path = '<iso>, public' never reaps public's
// cutover tables or global staging schemas.
func TestFactRecordsPartitionCutoverScaffoldingDroppedLive(t *testing.T) {
	ctx, db := openCutoverCleanupDB(t)
	assertCutoverScaffoldingAbsent(t, ctx, db)
	assertPartitionedFactRecordsLive(t, ctx, db)

	def531 := Definition{Name: "drop_fact_records_partition_cutover_scaffolding", Path: "test/531_drop_fact_records_partition_cutover_scaffolding.sql", SQL: cutoverCleanup531SQL}

	t.Run("recreated_populated_leftovers_and_delta_trigger", func(t *testing.T) {
		for _, stmt := range []string{
			`CREATE SCHEMA eshu_partition_cutover_old`,
			`CREATE TABLE eshu_partition_cutover_old.fact_records (fact_id TEXT)`,
			`CREATE SCHEMA eshu_partition_stage`,
			`CREATE TABLE eshu_partition_stage.fact_records (fact_id TEXT)`,
			`CREATE TABLE fact_records_cutover_old (fact_id TEXT)`,
			`CREATE TABLE fact_records_partition_shadow (domain_family TEXT NOT NULL, fact_id TEXT NOT NULL) PARTITION BY LIST (domain_family)`,
			`CREATE TABLE fact_records_partition_shadow_code PARTITION OF fact_records_partition_shadow FOR VALUES IN ('code')`,
			`CREATE TABLE fact_records_partition_delta (seq BIGSERIAL PRIMARY KEY, domain_family TEXT NOT NULL, fact_id TEXT NOT NULL, op CHAR(1) NOT NULL)`,
			`CREATE TABLE fact_records_partition_backfill_markers (marker_name TEXT PRIMARY KEY, contract_version TEXT NOT NULL, completed_at TIMESTAMPTZ NOT NULL)`,
			`CREATE TABLE fact_records_partition_backfill_progress (marker_name TEXT PRIMARY KEY, phase TEXT NOT NULL DEFAULT 'copy')`,
			`CREATE OR REPLACE FUNCTION fact_records_capture_partition_delta() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`,
			`CREATE TRIGGER fact_records_partition_delta_capture_trg AFTER INSERT OR UPDATE OR DELETE ON fact_records FOR EACH ROW EXECUTE FUNCTION fact_records_capture_partition_delta()`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("recreate leftover %q: %v", stmt, err)
			}
		}
		for i := 0; i < 2; i++ {
			if err := ApplyDefinitions(ctx, SQLDB{DB: db}, []Definition{def531}); err != nil {
				t.Fatalf("apply 531 (pass %d): %v", i+1, err)
			}
		}
		assertCutoverScaffoldingAbsent(t, ctx, db)
		assertPartitionedFactRecordsLive(t, ctx, db)
	})

	t.Run("refuses_pre_cutover_absent_and_unpartitioned_fact_records", func(t *testing.T) {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open conn: %v", err)
		}
		defer func() { _ = conn.Close() }()

		const absentSchema = "eshu_531_absent"
		const heapSchema = "eshu_531_heap"
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+absentSchema+` CASCADE`)
			_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+heapSchema+` CASCADE`)
		})

		for _, stmt := range []string{
			`CREATE SCHEMA ` + absentSchema,
			`CREATE TABLE ` + absentSchema + `.fact_records_partition_delta (seq BIGSERIAL PRIMARY KEY)`,
			`CREATE SCHEMA ` + heapSchema,
			`CREATE TABLE ` + heapSchema + `.fact_records (fact_id TEXT PRIMARY KEY)`,
			`CREATE TABLE ` + heapSchema + `.fact_records_partition_delta (seq BIGSERIAL PRIMARY KEY)`,
		} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("setup pre-cutover schema %q: %v", stmt, err)
			}
		}

		for _, tc := range []struct {
			schema  string
			wantErr string
		}{
			{absentSchema, "is absent"},
			{heapSchema, "is not partitioned yet"},
		} {
			if _, err := conn.ExecContext(ctx, `SET search_path TO `+tc.schema); err != nil {
				t.Fatalf("set search_path %s: %v", tc.schema, err)
			}
			_, err := conn.ExecContext(ctx, def531.SQL)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("531 in %s: err = %v, want substring %q", tc.schema, err, tc.wantErr)
			}
			var deltaPresent bool
			if err := conn.QueryRowContext(ctx,
				`SELECT to_regclass(format('%I.fact_records_partition_delta', $1::text)) IS NOT NULL`, tc.schema).
				Scan(&deltaPresent); err != nil {
				t.Fatalf("probe %s delta after refusal: %v", tc.schema, err)
			}
			if !deltaPresent {
				t.Fatalf("%s.fact_records_partition_delta dropped despite refusal", tc.schema)
			}
		}
	})

	t.Run("isolated_schema_search_path_never_reaps_public", func(t *testing.T) {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("open conn: %v", err)
		}
		defer func() { _ = conn.Close() }()

		const isoSchema = "eshu_531_iso"
		publicTables := []string{
			"fact_records_partition_delta",
			"fact_records_partition_backfill_markers",
			"fact_records_partition_backfill_progress",
			"fact_records_partition_shadow",
			"fact_records_cutover_old",
		}
		t.Cleanup(func() {
			_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+isoSchema+` CASCADE`)
			_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS eshu_partition_cutover_old CASCADE`)
			_, _ = db.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS eshu_partition_stage CASCADE`)
			for _, tbl := range publicTables {
				_, _ = db.ExecContext(context.Background(), `DROP TABLE IF EXISTS public.`+tbl+` CASCADE`)
			}
		})

		for _, stmt := range []string{
			`CREATE SCHEMA eshu_partition_cutover_old`,
			`CREATE SCHEMA eshu_partition_stage`,
			`CREATE TABLE public.fact_records_partition_delta (seq BIGSERIAL PRIMARY KEY)`,
			`CREATE TABLE public.fact_records_partition_backfill_markers (marker_name TEXT PRIMARY KEY)`,
			`CREATE TABLE public.fact_records_partition_backfill_progress (marker_name TEXT PRIMARY KEY)`,
			`CREATE TABLE public.fact_records_partition_shadow (fact_id TEXT)`,
			`CREATE TABLE public.fact_records_cutover_old (fact_id TEXT)`,
			`CREATE SCHEMA ` + isoSchema,
			`CREATE TABLE ` + isoSchema + `.fact_records (domain_family TEXT NOT NULL, fact_id TEXT NOT NULL) PARTITION BY LIST (domain_family)`,
			`CREATE TABLE ` + isoSchema + `.fact_records_code PARTITION OF ` + isoSchema + `.fact_records FOR VALUES IN ('code')`,
			`CREATE TABLE ` + isoSchema + `.fact_records_partition_delta (seq BIGSERIAL PRIMARY KEY)`,
			`CREATE TABLE ` + isoSchema + `.fact_records_partition_backfill_markers (marker_name TEXT PRIMARY KEY)`,
			`CREATE TABLE ` + isoSchema + `.fact_records_partition_backfill_progress (marker_name TEXT PRIMARY KEY)`,
			`CREATE TABLE ` + isoSchema + `.fact_records_partition_shadow (domain_family TEXT NOT NULL, fact_id TEXT NOT NULL) PARTITION BY LIST (domain_family)`,
			`CREATE TABLE ` + isoSchema + `.fact_records_partition_shadow_code PARTITION OF ` + isoSchema + `.fact_records_partition_shadow FOR VALUES IN ('code')`,
			`CREATE TABLE ` + isoSchema + `.fact_records_cutover_old (fact_id TEXT)`,
			`CREATE OR REPLACE FUNCTION ` + isoSchema + `.fact_records_capture_partition_delta() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`,
			`CREATE TRIGGER fact_records_partition_delta_capture_trg AFTER INSERT ON ` + isoSchema + `.fact_records FOR EACH ROW EXECUTE FUNCTION ` + isoSchema + `.fact_records_capture_partition_delta()`,
		} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("setup isolated-schema fixture %q: %v", stmt, err)
			}
		}

		// Execute 531 twice with search_path = '<iso>, public' (the exact
		// isolated-schema harness setting). Pass 1 reaps isoSchema; pass 2
		// proves re-apply never falls through to public.
		if _, err := conn.ExecContext(ctx, `SET search_path TO `+isoSchema+`, public`); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		for pass := 1; pass <= 2; pass++ {
			if _, err := conn.ExecContext(ctx, def531.SQL); err != nil {
				t.Fatalf("apply 531 in %s (pass %d): %v", isoSchema, pass, err)
			}
		}

		// Every isoSchema cutover object must be gone.
		for _, tbl := range publicTables {
			var isoPresent bool
			if err := conn.QueryRowContext(ctx,
				`SELECT to_regclass(format('%I.%I', $1::text, $2::text)) IS NOT NULL`, isoSchema, tbl).
				Scan(&isoPresent); err != nil {
				t.Fatalf("probe %s.%s: %v", isoSchema, tbl, err)
			}
			if isoPresent {
				t.Fatalf("%s.%s still present after 531", isoSchema, tbl)
			}
		}
		var isoFns, isoTrgs int
		if err := conn.QueryRowContext(ctx, `
			SELECT
			  (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			    WHERE n.nspname = $1 AND p.proname = 'fact_records_capture_partition_delta'),
			  (SELECT count(*) FROM pg_trigger
			    WHERE tgrelid = to_regclass(format('%I.fact_records', $1::text))
			      AND tgname = 'fact_records_partition_delta_capture_trg' AND NOT tgisinternal)`, isoSchema).
			Scan(&isoFns, &isoTrgs); err != nil {
			t.Fatalf("probe %s fn/trg: %v", isoSchema, err)
		}
		if isoFns != 0 || isoTrgs != 0 {
			t.Fatalf("%s leftovers: functions=%d triggers=%d, want 0/0", isoSchema, isoFns, isoTrgs)
		}

		// Every public cutover table and both global staging schemas must survive untouched.
		for _, tbl := range publicTables {
			var pubPresent bool
			if err := conn.QueryRowContext(ctx,
				`SELECT to_regclass(format('public.%I', $1::text)) IS NOT NULL`, tbl).
				Scan(&pubPresent); err != nil {
				t.Fatalf("probe public.%s: %v", tbl, err)
			}
			if !pubPresent {
				t.Fatalf("public.%s was dropped by isolated-schema 531 under search_path = '%s, public'", tbl, isoSchema)
			}
		}
		var globalSchemas int
		if err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_namespace WHERE nspname IN ('eshu_partition_cutover_old', 'eshu_partition_stage')`).
			Scan(&globalSchemas); err != nil {
			t.Fatalf("probe global schemas: %v", err)
		}
		if globalSchemas != 2 {
			t.Fatalf("global staging schemas surviving isolated 531 = %d, want 2", globalSchemas)
		}
	})
}

// definitionByMigrationFile finds one bootstrap definition by its migration
// file name so the proof can re-apply exactly the shipped statement.

// seedCutoverCleanupCorpus inserts one active scope generation, one legacy
// reducer_container_image_identity fact visible through the view, and one
// fact in each of the other seven domain families so an unpruned plan would
// have to execute every leaf.
func seedCutoverCleanupCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	stmts := []struct {
		label string
		sql   string
		args  []any
	}{
		{"scope", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ('scope-530', 'repository', 'git', 'scope-530', 'git', 'scope-530', $1, $1, 'active', 'gen-530', '{}'::jsonb)`, []any{now}},
		{"generation", `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
			VALUES ('gen-530', 'scope-530', 'synthetic', $1, $1, 'active', $1, '{}'::jsonb)`, []any{now}},
		{"scope state", `INSERT INTO container_image_identity_scope_state (scope_id, active_generation_id, activation_epoch, active_set_id)
			VALUES ('scope-530', 'gen-530', 1, NULL)
			ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, active_set_id = NULL`, nil},
		{"identity fact", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ('fact-identity-530', 'scope-530', 'gen-530', 'reducer_container_image_identity', 'reducer_derived', 'fact-identity-530', 'reducer', 'fact-identity-530', $1, $1, FALSE,
				jsonb_build_object('digest', 'sha256:530', 'image_ref', 'img:530', 'repository_id', 'repo-530'))`, []any{now}},
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %s: %v", stmt.label, err)
		}
	}
	otherKinds := []string{
		"file", "documentation_document", "aws_resource",
		"aws_iam_access_analyzer_finding", "ci.artifact",
		"vulnerability.cve", "change.record",
	}
	for i, kind := range otherKinds {
		factID := fmt.Sprintf("fact-other-%d", i)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, 'scope-530', 'gen-530', $2, fact_domain_family($2), $1, 'git', $1, $3, $3, FALSE, '{}'::jsonb)`,
			factID, kind, now); err != nil {
			t.Fatalf("seed other-family fact %s: %v", kind, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}
}

// executedFactRecordLeaves returns the sorted fact_records leaf relations a
// query actually executed (Actual Loops > 0) under EXPLAIN ANALYZE.
func executedFactRecordLeaves(t *testing.T, ctx context.Context, db *sql.DB, query string) []string {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+query).Scan(&raw); err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	var docs []cutoverCleanupPlanDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("unmarshal explain JSON: len=%d err=%v", len(docs), err)
	}
	seen := map[string]bool{}
	var walk func(node cutoverCleanupPlanNode)
	walk = func(node cutoverCleanupPlanNode) {
		if strings.HasPrefix(node.RelationName, "fact_records_") && node.ActualLoops > 0 {
			seen[node.RelationName] = true
		}
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(docs[0].Plan)
	leaves := make([]string, 0, len(seen))
	for leaf := range seen {
		leaves = append(leaves, leaf)
	}
	sort.Strings(leaves)
	return leaves
}

// assertViewMatchesUnpruned478 derives the unpruned twin from migration
// 478's shipped file (only the view name changes) and requires bidirectional
// EXCEPT ALL parity of 0/0 against the pruned 530 view.
func assertViewMatchesUnpruned478(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	twin := strings.Replace(cutoverCleanup478SQL,
		"CREATE OR REPLACE VIEW container_image_identity_current_supports",
		"CREATE OR REPLACE VIEW container_image_identity_current_supports_unpruned_530", 1)
	if twin == cutoverCleanup478SQL {
		t.Fatal("migration 478 view header not found for twin derivation")
	}
	if _, err := db.ExecContext(ctx, twin); err != nil {
		t.Fatalf("create unpruned twin view: %v", err)
	}
	var onlyPruned, onlyUnpruned int
	if err := db.QueryRowContext(ctx, `
		SELECT
		  (SELECT count(*) FROM (SELECT * FROM container_image_identity_current_supports EXCEPT ALL SELECT * FROM container_image_identity_current_supports_unpruned_530) d),
		  (SELECT count(*) FROM (SELECT * FROM container_image_identity_current_supports_unpruned_530 EXCEPT ALL SELECT * FROM container_image_identity_current_supports) d)`).
		Scan(&onlyPruned, &onlyUnpruned); err != nil {
		t.Fatalf("EXCEPT ALL parity: %v", err)
	}
	if onlyPruned != 0 || onlyUnpruned != 0 {
		t.Fatalf("EXCEPT ALL parity = %d/%d, want 0/0", onlyPruned, onlyUnpruned)
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM container_image_identity_current_supports`).Scan(&rows); err != nil {
		t.Fatalf("count view rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("view rows = %d, want the 1 seeded legacy identity", rows)
	}
}

// assertSecurityInvokerPreserved requires the 530 view to keep
// security_invoker=true in its reloptions.
func assertSecurityInvokerPreserved(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var options string
	if err := db.QueryRowContext(ctx, `
		SELECT COALESCE(array_to_string(reloptions, ','), '')
		FROM pg_class
		WHERE oid = to_regclass(format('%I.container_image_identity_current_supports', current_schema()))`).
		Scan(&options); err != nil {
		t.Fatalf("read view reloptions: %v", err)
	}
	if !strings.Contains(options, "security_invoker=true") {
		t.Fatalf("view reloptions = %q, want security_invoker=true", options)
	}
}

// assertDomainFamilyColumnGrantGate creates two least-privilege roles that
// can read every view input except that only one holds SELECT
// (domain_family) on fact_records; the granted role must read the view and
// the other must fail closed with SQLSTATE 42501.
func assertDomainFamilyColumnGrantGate(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	allowed := "eshu_530_allowed_" + suffix
	denied := "eshu_530_denied_" + suffix
	factColumns := "fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, " +
		"collector_kind, fencing_token, source_confidence, source_system, source_fact_key, source_uri, " +
		"source_record_id, observed_at, ingested_at, is_tombstone, payload"
	for _, stmt := range []string{
		`CREATE ROLE ` + allowed + ` NOLOGIN`,
		`CREATE ROLE ` + denied + ` NOLOGIN`,
		`GRANT USAGE ON SCHEMA public TO ` + allowed + `, ` + denied,
		`GRANT SELECT ON container_image_identity_current_supports, container_image_identity_scope_state, container_image_identity_supports, container_image_identity_support_sets, ingestion_scopes, scope_generations TO ` + allowed + `, ` + denied,
		`GRANT SELECT (` + factColumns + `) ON fact_records TO ` + denied,
		`GRANT SELECT (` + factColumns + `, domain_family) ON fact_records TO ` + allowed,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("role setup %q: %v", stmt, err)
		}
	}
	t.Cleanup(func() {
		for _, role := range []string{allowed, denied} {
			_, _ = db.ExecContext(context.Background(), `DROP OWNED BY `+role)
			_, _ = db.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
		}
	})

	probe := func(role string) error {
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, `SET ROLE `+role); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), `RESET ROLE`) }()
		var n int
		return conn.QueryRowContext(ctx, `SELECT count(*) FROM container_image_identity_current_supports`).Scan(&n)
	}
	if err := probe(allowed); err != nil {
		t.Fatalf("role with SELECT (domain_family) reading view: %v, want success", err)
	}
	err := probe(denied)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("role without SELECT (domain_family) reading view: err = %v, want SQLSTATE 42501", err)
	}
}

// assertCutoverScaffoldingAbsent requires every #11944 cutover-only object
// to be absent from the current schema and the two staging schemas to be
// absent database-wide.
func assertCutoverScaffoldingAbsent(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	tables := []string{
		"fact_records_partition_delta",
		"fact_records_partition_backfill_markers",
		"fact_records_partition_backfill_progress",
		"fact_records_partition_shadow",
		"fact_records_cutover_old",
	}
	for _, table := range tables {
		var present bool
		if err := db.QueryRowContext(ctx,
			`SELECT to_regclass(format('%I.%I', current_schema(), $1::text)) IS NOT NULL`, table).
			Scan(&present); err != nil {
			t.Fatalf("probe %s: %v", table, err)
		}
		if present {
			t.Fatalf("cutover table %s still present after 531", table)
		}
	}
	var schemas, functions, triggers int
	if err := db.QueryRowContext(ctx, `
		SELECT
		  (SELECT count(*) FROM pg_namespace WHERE nspname IN ('eshu_partition_cutover_old', 'eshu_partition_stage')),
		  (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		    WHERE n.nspname = current_schema() AND p.proname = 'fact_records_capture_partition_delta'),
		  (SELECT count(*) FROM pg_trigger
		    WHERE tgrelid = to_regclass(format('%I.fact_records', current_schema()))
		      AND tgname = 'fact_records_partition_delta_capture_trg' AND NOT tgisinternal)`).
		Scan(&schemas, &functions, &triggers); err != nil {
		t.Fatalf("probe schemas/function/trigger: %v", err)
	}
	if schemas != 0 || functions != 0 || triggers != 0 {
		t.Fatalf("cutover leftovers: schemas=%d delta_functions=%d delta_triggers=%d, want 0/0/0", schemas, functions, triggers)
	}
}

// assertPartitionedFactRecordsLive requires fact_records to stay a
// partitioned parent with exactly 8 leaves and to accept a live write/read.
func assertPartitionedFactRecordsLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var relkind string
	var leaves int
	if err := db.QueryRowContext(ctx, `
		SELECT c.relkind::text, (SELECT count(*) FROM pg_inherits WHERE inhparent = c.oid)
		FROM pg_class c
		WHERE c.oid = to_regclass(format('%I.fact_records', current_schema()))`).
		Scan(&relkind, &leaves); err != nil {
		t.Fatalf("probe fact_records shape: %v", err)
	}
	if relkind != "p" || leaves != 8 {
		t.Fatalf("fact_records relkind=%q leaves=%d, want p/8", relkind, leaves)
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ('scope-531', 'repository', 'git', 'scope-531', 'git', 'scope-531', $1, $1, 'active', 'gen-531', '{}'::jsonb)
		ON CONFLICT (scope_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed 531 scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ('gen-531', 'scope-531', 'synthetic', $1, $1, 'active', $1, '{}'::jsonb)
		ON CONFLICT (generation_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed 531 generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ('fact-531-live', 'scope-531', 'gen-531', 'file', 'code', 'fact-531-live', 'git', 'fact-531-live', $1, $1, FALSE, '{}'::jsonb)
		ON CONFLICT (domain_family, fact_id) DO NOTHING`, now); err != nil {
		t.Fatalf("live fact write after 531: %v", err)
	}
	var family string
	if err := db.QueryRowContext(ctx,
		`SELECT domain_family FROM fact_records WHERE fact_id = 'fact-531-live'`).Scan(&family); err != nil {
		t.Fatalf("live fact read after 531: %v", err)
	}
	if family != "code" {
		t.Fatalf("live fact domain_family = %q, want code", family)
	}
}
