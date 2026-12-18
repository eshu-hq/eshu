// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var retired532FactRecordIndexes = []struct {
	indexName     string
	migrationName string
}{
	{"fact_records_supply_chain_impact_active_scan_idx", "drop_fact_records_supply_chain_impact_active_scan_idx"},
	{"fact_records_supply_chain_impact_winners_keyed_idx", "drop_fact_records_supply_chain_impact_winners_keyed_idx"},
	{"fact_records_container_image_identity_digest_idx", "drop_fact_records_container_image_identity_digest_idx"},
	{"fact_records_container_image_identity_ref_idx", "drop_fact_records_container_image_identity_ref_idx"},
	{"fact_records_container_image_identity_outcome_idx", "drop_fact_records_container_image_identity_outcome_idx"},
	{"fact_records_container_image_identity_legacy_cleanup_idx", "drop_fact_records_container_image_identity_legacy_cleanup_idx"},
	{"fact_records_kubernetes_live_pod_template_object_idx", "drop_fact_records_kubernetes_live_pod_template_object_idx"},
	{"fact_records_kubernetes_live_namespace_lookup_idx", "drop_fact_records_kubernetes_live_namespace_lookup_idx"},
	{"fact_records_anchor_payload_trgm_idx_code", "drop_fact_records_anchor_payload_trgm_idx_code"},
	{"fact_records_anchor_payload_trgm_idx_cloud_infra", "drop_fact_records_anchor_payload_trgm_idx_cloud_infra"},
	{"fact_records_anchor_payload_trgm_idx", "drop_fact_records_anchor_payload_trgm_idx"},
}

func openMigration532ProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	optIn := reducerFairnessProofOptIn(t, dsn)
	var adminDSN string
	if dsn != "" {
		var err error
		adminDSN, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("derive Postgres administrative DSN: %v", err)
		}
	}
	return openDisposablePublicBootstrapCloneDB(
		t,
		adminDSN,
		optIn,
		"set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 (or ESHU_REDUCER_FAIRNESS_PROOF_DSN/_DISPOSABLE) to run the #12920 migration 532 live proof",
		postgresproof.FlavourPublicBootstrap,
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		},
	)
}

// TestMigration532DropObsoleteFactIndexesShape pins the static #12920 contract:
// all 11 532a-532k migrations exist as sole-statement DROP INDEX CONCURRENTLY
// IF EXISTS definitions, and Go bootstrap DDL no longer recreates the retired
// supply-chain impact or container-image identity indexes.
func TestMigration532DropObsoleteFactIndexesShape(t *testing.T) {
	t.Parallel()

	defsByName := make(map[string]Definition)
	for _, def := range BootstrapDefinitions() {
		defsByName[def.Name] = def
	}

	for _, retired := range retired532FactRecordIndexes {
		def, ok := defsByName[retired.migrationName]
		if !ok {
			t.Fatalf("missing bootstrap definition %s", retired.migrationName)
		}
		want := "DROP INDEX CONCURRENTLY IF EXISTS " + retired.indexName + ";"
		if !strings.Contains(def.SQL, want) {
			t.Errorf("migration %s missing %q:\n%s", retired.migrationName, want, def.SQL)
		}
		if !coordination.IsSoleConcurrentIndexStatement(def.SQL) {
			t.Errorf("migration %s is not a sole concurrent-index statement:\n%s", retired.migrationName, def.SQL)
		}
		// containerImageIdentityCutoverSchemaSQL is pinned byte-for-byte to
		// immutable migration 088 by TestContainerImageIdentityCutoverMigrationMatchesBootstrapMirror;
		// all other retired indexes must be absent from factRecordSchemaSQL.
		if retired.indexName != "fact_records_container_image_identity_legacy_cleanup_idx" && strings.Contains(factRecordSchemaSQL, retired.indexName) {
			t.Errorf("factRecordSchemaSQL must not recreate retired index %s", retired.indexName)
		}
	}
}

// TestMigration532DropObsoleteFactIndexesAndV3KeyedLookupLive proves on live
// PostgreSQL 18.7 that:
//  1. Full ApplyBootstrap records all 532a-532k migrations with exact checksums.
//  2. Every retired index (6 write-stopped supply_chain_impact /
//     container_image_identity indexes, 2 unblocked kubernetes_live indexes,
//     and both post-524 anchor_payload_trgm_idx leaves plus the unsplit name)
//     is absent across fact_records parent AND all 8 domain-family leaves.
//  3. Re-applying 532a-532k directly and re-running ApplyBootstrap are 100%
//     idempotent while preserving OIDs of surviving active indexes (pkey,
//     scope_generation, sbom, security_alert, incident, and work_item).
//  4. relationship_reference_candidate_keys v3 keyed lookups
//     (LoadAnchorScopedRelationshipFacts / LoadAnchorScopedRelationshipFactsBudgetPaged)
//     stay 100% accurate and use relationship_reference_candidate_keys_tokens_gin_idx
//     and _unconditional_markers_idx under both force_custom_plan and
//     force_generic_plan without fact_records_anchor_payload_trgm_idx.
func TestMigration532DropObsoleteFactIndexesAndV3KeyedLookupLive(t *testing.T) {
	ctx, database := openMigration532ProofDB(t)

	defs := BootstrapDefinitions()
	recorded := mustQueryInt(t, ctx, database, `SELECT count(*) FROM eshu_schema_migrations WHERE variant = 'full'`)
	if recorded != len(defs) {
		t.Fatalf("recorded variant='full' migrations = %d, want %d (0 skips)", recorded, len(defs))
	}
	defsByName := make(map[string]Definition, len(defs))
	for _, def := range defs {
		defsByName[def.Name] = def
	}
	for _, retired := range retired532FactRecordIndexes {
		def := defsByName[retired.migrationName]
		var gotChecksum string
		if err := database.QueryRowContext(ctx,
			`SELECT checksum_sha256 FROM eshu_schema_migrations WHERE path = $1 AND variant = 'full'`,
			def.Path,
		).Scan(&gotChecksum); err != nil {
			t.Fatalf("migration %s not recorded in eshu_schema_migrations: %v", def.Path, err)
		}
		if want := migrationChecksum(def.SQL); gotChecksum != want {
			t.Fatalf("migration %s checksum = %s, want %s", def.Path, gotChecksum, want)
		}
	}

	leafCount := mustQueryInt(t, ctx, database, `
SELECT count(*)
FROM pg_inherits
WHERE inhparent = to_regclass(format('%I.fact_records', current_schema()))`)
	if leafCount != 8 {
		t.Fatalf("fact_records leaf partition count = %d, want 8", leafCount)
	}

	assertRetiredAbsent := func(stage string) {
		t.Helper()
		for _, retired := range retired532FactRecordIndexes {
			if n := mustQueryInt(t, ctx, database, `
SELECT count(*)
FROM pg_index i
JOIN pg_class idx ON idx.oid = i.indexrelid
JOIN pg_class tbl ON tbl.oid = i.indrelid
JOIN pg_namespace n ON n.oid = tbl.relnamespace
WHERE n.nspname = current_schema()
  AND idx.relname = $1
  AND (
    tbl.relname = 'fact_records'
    OR tbl.oid IN (
      SELECT inhrelid FROM pg_inherits
      WHERE inhparent = to_regclass(format('%I.fact_records', current_schema()))
    )
  )`, retired.indexName); n != 0 {
				t.Fatalf("%s: retired index %s still attached to fact_records parent or leaf", stage, retired.indexName)
			}
			if n := mustQueryInt(t, ctx, database, `
SELECT count(*)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND c.relkind IN ('i', 'I')
  AND c.relname = $1`, retired.indexName); n != 0 {
				t.Fatalf("%s: retired index relation %s still exists in pg_class", stage, retired.indexName)
			}
		}
		if n := mustQueryInt(t, ctx, database, `
SELECT count(*)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND c.relkind IN ('i', 'I')
  AND c.relname LIKE 'fact_records_anchor_payload_trgm_idx%'`); n != 0 {
			t.Fatalf("%s: found %d residual fact_records_anchor_payload_trgm_idx* relations", stage, n)
		}
	}
	assertRetiredAbsent("initial_bootstrap")

	requiredSurviving := []string{
		"fact_records_pkey",
		"fact_records_scope_generation_idx",
		"fact_records_scope_generation_keyset_idx",
		"fact_records_collector_status_active_idx",
		"fact_records_sbom_component_purl_idx",
		"fact_records_sbom_component_cpe_product_idx",
		"fact_records_supply_chain_impact_package_id_idx",
		"fact_records_incident_context_record_lookup_idx",
		"fact_records_work_item_record_key_idx",
	}
	oidsBefore := make(map[string]uint32, len(requiredSurviving))
	for _, idxName := range requiredSurviving {
		var oid uint32
		var valid, ready bool
		if err := database.QueryRowContext(ctx, `
SELECT c.oid, i.indisvalid, i.indisready
FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&oid, &valid, &ready); err != nil {
			t.Fatalf("required surviving index %s missing: %v", idxName, err)
		}
		if !valid || !ready {
			t.Fatalf("required surviving index %s valid=%t ready=%t, want true/true", idxName, valid, ready)
		}
		oidsBefore[idxName] = oid
	}

	// Re-apply every 532a-532k migration directly (autocommit) and replay full
	// ApplyBootstrap to verify 100% idempotency and zero surviving OID churn.
	for _, retired := range retired532FactRecordIndexes {
		if _, err := database.ExecContext(ctx, MigrationSQL(retired.migrationName)); err != nil {
			t.Fatalf("direct idempotent re-apply of %s: %v", retired.migrationName, err)
		}
	}
	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("idempotent ApplyBootstrap replay: %v", err)
	}
	assertRetiredAbsent("after_reapply")
	for idxName, wantOID := range oidsBefore {
		var gotOID uint32
		if err := database.QueryRowContext(ctx, `
SELECT c.oid
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&gotOID); err != nil {
			t.Fatalf("recheck surviving index %s: %v", idxName, err)
		}
		if gotOID != wantOID {
			t.Fatalf("surviving index %s OID changed from %d to %d on replay", idxName, wantOID, gotOID)
		}
	}

	t.Run("v3_keyed_anchor_lookup_accurate_and_indexed_without_trgm", func(t *testing.T) {
		verifyMigration532V3KeyedAnchorLookup(t, ctx, database)
	})
}

func verifyMigration532V3KeyedAnchorLookup(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.December, 18, 0, 0, 0, 0, time.UTC)

	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}

	// Seed active code + cloud_infra scopes, superseded generation, tombstone, and noise rows.
	exec("scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES
  ('git-repository-scope:repo-src', 'repository', 'git', 'repo-src', 'git', 'p0', $1, $1, 'active', 'gen-src-v2'),
  ('gcp:project:proj-532:relationship:global', 'account', 'gcp', 'proj-532', 'gcp', 'p0', $1, $1, 'active', 'gen-gcp-v1')`, at)
	exec("generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES
  ('gen-src-v1', 'git-repository-scope:repo-src', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded'),
  ('gen-src-v2', 'git-repository-scope:repo-src', 'snapshot', $1, $1, 'active'),
  ('gen-gcp-v1', 'gcp:project:proj-532:relationship:global', 'snapshot', $1, $1, 'active')`, at)
	exec("target facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES
  ('f-532-code-anchor', 'git-repository-scope:repo-src', 'gen-src-v2', 'content', fact_domain_family('content'), 'sk-1', 'git', 'sfk-1', $1, $1, FALSE, '{"repo_id":"repo-src","content_path":"main.tf","content_body":"calls checkout-ledger-svc"}'::jsonb),
  ('f-532-code-marker', 'git-repository-scope:repo-src', 'gen-src-v2', 'file', fact_domain_family('file'), 'sk-2', 'git', 'sfk-2', $1::timestamptz + interval '1 second', $1, FALSE, '{"repo_id":"repo-src","relative_path":"apps/app.yaml","content":"kind: Application"}'::jsonb),
  ('f-532-gcp-anchor', 'gcp:project:proj-532:relationship:global', 'gen-gcp-v1', 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'), 'sk-3', 'gcp', 'sfk-3', $1::timestamptz + interval '2 seconds', $1, FALSE, '{"target":"checkout-ledger-svc"}'::jsonb),
  ('f-532-superseded', 'git-repository-scope:repo-src', 'gen-src-v1', 'content', fact_domain_family('content'), 'sk-4', 'git', 'sfk-4', $1::timestamptz - interval '1 hour', $1, FALSE, '{"repo_id":"repo-src","content_body":"calls checkout-ledger-svc"}'::jsonb),
  ('f-532-tombstone', 'git-repository-scope:repo-src', 'gen-src-v2', 'content', fact_domain_family('content'), 'sk-5', 'git', 'sfk-5', $1::timestamptz + interval '3 seconds', $1, TRUE, '{"repo_id":"repo-src","content_body":"calls checkout-ledger-svc"}'::jsonb)`, at)
	exec("noise facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'f-532-noise-' || g, 'git-repository-scope:repo-src', 'gen-src-v2', 'content', fact_domain_family('content'),
       'sk-noise-' || g, 'git', 'sfk-noise-' || g, $1::timestamptz + (g || ' milliseconds')::interval, $1, FALSE,
       jsonb_build_object('repo_id', 'repo-src', 'content_path', 'src/file-' || g || '.go', 'content_body', 'unrelated-' || g)
FROM generate_series(1, 500) AS g`, at)
	exec("gcp noise facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'f-532-gcp-noise-' || g, 'gcp:project:proj-532:relationship:global', 'gen-gcp-v1', 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'),
       'sk-gcp-noise-' || g, 'gcp', 'sfk-gcp-noise-' || g, $1::timestamptz + (g || ' milliseconds')::interval, $1, FALSE,
       jsonb_build_object('target', 'unrelated-gcp-' || g, 'pad', repeat('p', 200))
FROM generate_series(1, 500) AS g`, at)

	store := SQLDB{DB: database}
	var state RelationshipReferenceCandidateKeyBackfillState
	var ready bool
	for step := 0; step < 50; step++ {
		rep, err := RunRelationshipReferenceCandidateKeyBackfillPass(ctx, store, &state, 50, 500, time.Minute)
		if err != nil {
			t.Fatalf("v3 backfill step %d: %v", step, err)
		}
		if rep.Ready {
			ready = true
			break
		}
	}
	if !ready {
		t.Fatal("relationship_reference_candidate_keys v3 backfill did not converge to Ready=true")
	}
	exec("analyze", `VACUUM ANALYZE fact_records, relationship_reference_candidate_keys, ingestion_scopes, scope_generations`)

	catalog := []relationships.CatalogEntry{
		{RepoID: "repo-checkout", Aliases: []string{"repo-checkout", "checkout-ledger-svc"}},
	}
	loaded, stats, err := backfill.LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, store, catalog, catalog, backfill.RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("LoadAnchorScopedRelationshipFactsBudgetPaged: %v", err)
	}
	gotIDs := make([]string, 0, len(loaded))
	for _, env := range loaded {
		gotIDs = append(gotIDs, env.FactID)
	}
	wantIDs := []string{"f-532-code-anchor", "f-532-code-marker", "f-532-gcp-anchor"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("LoadAnchorScopedRelationshipFactsBudgetPaged IDs = %v (stats=%+v), want %v", gotIDs, stats, wantIDs)
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	explainPlan := func(name, query, mode, paramTypes, execArgs string) string {
		t.Helper()
		stmtName := fmt.Sprintf("m532_%s_%s", name, mode)
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s (%s) AS %s", stmtName, paramTypes, query)); err != nil {
			t.Fatalf("prepare %s: %v", stmtName, err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin %s: %v", stmtName, err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
			t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, execArgs))
		if err != nil {
			t.Fatalf("explain %s: %v", stmtName, err)
		}
		defer func() { _ = rows.Close() }()
		var b strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan plan line: %v", err)
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("plan rows: %v", err)
		}
		return b.String()
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		qa := explainPlan("qa", backfill.ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, mode, "int", "50")
		qb := explainPlan("qb", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, mode, "text[], int", "ARRAY['checkout-ledger-svc']::text[], 50")
		if !strings.Contains(qa, "relationship_reference_candidate_keys_unconditional_markers_idx") {
			t.Fatalf("Query A (%s) missing _unconditional_markers_idx:\n%s", mode, qa)
		}
		if !strings.Contains(qb, "relationship_reference_candidate_keys_tokens_gin_idx") {
			t.Fatalf("Query B (%s) missing _tokens_gin_idx:\n%s", mode, qb)
		}
		for label, plan := range map[string]string{"Query A": qa, "Query B": qb} {
			if strings.Contains(plan, "fact_records_anchor_payload_trgm_idx") {
				t.Fatalf("%s (%s) unexpectedly referenced retired trigram GIN:\n%s", label, mode, plan)
			}
			if planSeqScansOwnedLeafOrRowReturningSibling(plan, "fact_records_code") {
				t.Fatalf("%s (%s) seq-scanned fact_records_code or a row-returning sibling:\n%s", label, mode, plan)
			}
		}
	}
}
