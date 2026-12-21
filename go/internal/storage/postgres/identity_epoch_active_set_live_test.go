// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7805 disposable PostgreSQL 18 proof, on the migrated schema in a private schema, that deleting superseded-generation identity facts leaves the epoch unchanged while an active-generation insert or delete moves it, and that the identity page serves only non-tombstone identity facts of a scope's active generation; timing evidence: the same page query loads the 546k-row active set in 4.7s (#7805)
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE ESHU_IDENTITY_EPOCH_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// Proof-specific environment pair for the #7805 identity epoch proofs, in the
// convention of the other live-postgres-readiness rows: the DSN names the
// administrative postgres database of a disposable server, and the DISPOSABLE
// flag acknowledges that the proof may create and drop a schema there.
const (
	identityEpochProofDSNEnv        = "ESHU_IDENTITY_EPOCH_PROOF_DSN"
	identityEpochProofDisposableEnv = "ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE"
)

// openIdentityEpochProofSchema returns a database handle whose search_path
// holds a private schema built by the real bootstrap migrations, so the proofs
// run against the production tables and indexes without touching, or being
// disturbed by, any other writer on the server. Local runs may set
// ESHU_POSTGRES_TEST_DSN directly; the readiness runner sets only the family
// pair, and a family DSN without its disposable acknowledgment fails closed.
func openIdentityEpochProofSchema(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv(identityEpochProofDSNEnv)); dsn != "" {
		if os.Getenv(identityEpochProofDisposableEnv) != "1" {
			t.Fatalf("%s is set without %s=1", identityEpochProofDSNEnv, identityEpochProofDisposableEnv)
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	return openGenerationRetentionMigratedSchema(t)
}

// TestIdentityEpochIgnoresSupersededGenerationRowsLive is the #7805 epoch
// regression against real Postgres. Deleting an identity fact of a superseded
// generation (what retention does every few minutes) must leave the epoch
// unchanged, while inserting or deleting an identity fact of the active
// generation must change it.
//
// Run locally with ESHU_IDENTITY_EPOCH_PROOF_DSN and
// ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE=1, or ESHU_POSTGRES_TEST_DSN.
func TestIdentityEpochIgnoresSupersededGenerationRowsLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochProofSchema(t)
	stamp := time.Now().Format("20060102-150405.000")
	scopeID := "live-epoch-active-set-" + stamp
	activeGen := "live-epoch-active-gen-" + stamp
	oldGen := "live-epoch-old-gen-" + stamp

	seedIngestionScopeLive(t, sqlDB, scopeID, activeGen)
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
		 VALUES ($1, $2, 'manual', $3, $3, 'superseded', $3)`,
		scopeID, oldGen, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("seed superseded generation: %v", err)
	}
	seedIdentityFactLive(t, sqlDB, scopeID, oldGen)
	seedIdentityFactLive(t, sqlDB, scopeID, activeGen)
	store := NewFactStore(SQLDB{DB: sqlDB})

	baseline, err := store.probeIdentityEpoch(ctx)
	if err != nil {
		t.Fatalf("baseline probe: %v", err)
	}

	// Retention-style delete on the superseded generation: epoch must not move.
	if _, err := sqlDB.ExecContext(ctx,
		`DELETE FROM fact_records WHERE scope_id = $1 AND generation_id = $2`, scopeID, oldGen); err != nil {
		t.Fatalf("delete superseded-generation fact: %v", err)
	}
	afterSupersededDelete, err := store.probeIdentityEpoch(ctx)
	if err != nil {
		t.Fatalf("probe after superseded delete: %v", err)
	}
	if afterSupersededDelete != baseline {
		t.Fatalf("deleting a superseded-generation fact moved the epoch: before=%+v after=%+v", baseline, afterSupersededDelete)
	}

	// An insert on the active generation must move the epoch.
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
		    collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		 VALUES ($1, $2, $3, 'oci_registry.image_tag_observation', $1, '1.0.0', 'oci_registry', 0, 'reported',
		    'oci_registry', $1, $4, $4, FALSE, '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation'))`,
		"fact-extra-"+stamp, scopeID, activeGen, time.Now().UTC().Add(time.Minute)); err != nil {
		t.Fatalf("insert active-generation fact: %v", err)
	}
	afterInsert, err := store.probeIdentityEpoch(ctx)
	if err != nil {
		t.Fatalf("probe after active insert: %v", err)
	}
	if afterInsert == afterSupersededDelete {
		t.Fatalf("inserting an active-generation fact did not move the epoch: %+v", afterInsert)
	}

	// A delete on the active generation must move the epoch back off the insert.
	if _, err := sqlDB.ExecContext(ctx,
		`DELETE FROM fact_records WHERE fact_id = $1`, "fact-extra-"+stamp); err != nil {
		t.Fatalf("delete active-generation fact: %v", err)
	}
	afterActiveDelete, err := store.probeIdentityEpoch(ctx)
	if err != nil {
		t.Fatalf("probe after active delete: %v", err)
	}
	if afterActiveDelete == afterInsert {
		t.Fatalf("deleting an active-generation fact did not move the epoch: %+v", afterActiveDelete)
	}
}

// TestIdentityPageQueryServesOnlyActiveGenerationsLive pins the row set of the
// identity page query against real Postgres after the #7805 rewrite from a JOIN
// to a hashed SubPlan filter. Only a non-tombstone identity fact whose
// generation is its scope's active generation AND whose generation row is
// status 'active' may be served.
//
// Run locally with ESHU_IDENTITY_EPOCH_PROOF_DSN and
// ESHU_IDENTITY_EPOCH_PROOF_DISPOSABLE=1, or ESHU_POSTGRES_TEST_DSN.
func TestIdentityPageQueryServesOnlyActiveGenerationsLive(t *testing.T) {
	sqlDB, ctx := openIdentityEpochProofSchema(t)
	stamp := time.Now().Format("20060102-150405.000")
	now := time.Now().UTC()
	scopeID := "live-page-scope-" + stamp
	activeGen := "live-page-active-" + stamp
	oldGen := "live-page-old-" + stamp
	staleScope := "live-page-stale-scope-" + stamp
	staleGen := "live-page-stale-gen-" + stamp

	seedIngestionScopeLive(t, sqlDB, scopeID, activeGen)
	// A scope whose active_generation_id points at a generation row that is no
	// longer status 'active' must serve nothing.
	seedIngestionScopeLive(t, sqlDB, staleScope, staleGen)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	exec(`INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status, superseded_at)
	      VALUES ($1, $2, 'manual', $3, $3, 'superseded', $3)`, scopeID, oldGen, now.Add(-time.Hour))
	exec(`UPDATE scope_generations SET status = 'superseded', superseded_at = $2 WHERE generation_id = $1`, staleGen, now)

	insertFact := func(factID, scope, gen, kind string, tombstone bool) {
		t.Helper()
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
		        collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		      VALUES ($1, $2, $3, $4, $1, '1.0.0', 'oci_registry', 0, 'reported', 'oci_registry', $1, $5, $5, $6, '{}'::jsonb, fact_domain_family($4))`,
			factID, scope, gen, kind, now, tombstone)
	}
	wantServed := "live-page-served-" + stamp
	insertFact(wantServed, scopeID, activeGen, "oci_registry.image_tag_observation", false)
	insertFact("live-page-superseded-"+stamp, scopeID, oldGen, "oci_registry.image_tag_observation", false)
	insertFact("live-page-tombstone-"+stamp, scopeID, activeGen, "oci_registry.image_tag_observation", true)
	insertFact("live-page-other-kind-"+stamp, scopeID, activeGen, "repository", false)
	insertFact("live-page-stale-"+stamp, staleScope, staleGen, "oci_registry.image_tag_observation", false)

	store := NewFactStore(SQLDB{DB: sqlDB})
	loaded, err := store.loadIdentityFactsUncached(ctx)
	if err != nil {
		t.Fatalf("loadIdentityFactsUncached: %v", err)
	}
	var mine []string
	for _, env := range loaded {
		if env.ScopeID == scopeID || env.ScopeID == staleScope {
			mine = append(mine, env.FactID)
		}
	}
	sort.Strings(mine)
	if want := fmt.Sprint([]string{wantServed}); fmt.Sprint(mine) != want {
		t.Fatalf("served fact ids for the test scopes = %v, want exactly %v", mine, want)
	}

	t.Run("domain_family_partition_pruning_and_null_parity", func(t *testing.T) {
		verifyIdentityEpochDomainFamilyPruningAndNullParityLive(t, ctx, sqlDB)
	})
}

type identityPartitionPlanAudit struct {
	raw                 string
	factRelations       []string
	indexNames          []string
	scopeGenFilters     []string
	rowsRemovedByFilter int64
	seqScanOnFacts      bool
	hasSort             bool
	executionTimeMS     float64
	sharedHitBlocks     int64
}

func explainIdentityPartitionPlanLive(
	t *testing.T,
	ctx context.Context,
	sqlDB *sql.DB,
	query string,
	args ...any,
) identityPartitionPlanAudit {
	t.Helper()
	var raw []byte
	if err := sqlDB.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) `+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v", err)
	}
	var docs []struct {
		Plan            map[string]any `json:"Plan"`
		ExecutionTimeMS float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode EXPLAIN JSON: %v (%d docs)\n%s", err, len(docs), raw)
	}
	relSet := make(map[string]struct{})
	idxSet := make(map[string]struct{})
	out := identityPartitionPlanAudit{
		raw:             string(raw),
		executionTimeMS: docs[0].ExecutionTimeMS,
	}
	if hit, ok := docs[0].Plan["Shared Hit Blocks"].(float64); ok {
		out.sharedHitBlocks = int64(hit)
	}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		rel, _ := node["Relation Name"].(string)
		idx, _ := node["Index Name"].(string)
		if strings.HasPrefix(rel, "fact_records") {
			relSet[rel] = struct{}{}
			if nodeType == "Seq Scan" {
				out.seqScanOnFacts = true
			}
		}
		if idx != "" && strings.HasPrefix(rel, "fact_records") {
			idxSet[idx] = struct{}{}
		}
		if (nodeType == "Index Only Scan" || nodeType == "Index Scan") && strings.HasPrefix(idx, "fact_records_identity_epoch_scope_gen_idx") {
			if rr, ok := node["Rows Removed by Filter"].(float64); ok {
				out.rowsRemovedByFilter += int64(rr)
			}
			if filter, _ := node["Filter"].(string); filter != "" {
				out.scopeGenFilters = append(out.scopeGenFilters, filter)
			}
		}
		if nodeType == "Sort" {
			out.hasSort = true
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)
	for rel := range relSet {
		out.factRelations = append(out.factRelations, rel)
	}
	sort.Strings(out.factRelations)
	for idx := range idxSet {
		out.indexNames = append(out.indexNames, idx)
	}
	sort.Strings(out.indexNames)
	return out
}

func verifyIdentityEpochDomainFamilyPruningAndNullParityLive(t *testing.T, ctx context.Context, sqlDB *sql.DB) {
	t.Helper()

	var relkind string
	var leafCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT c.relkind::text,
		       (SELECT count(*) FROM pg_inherits i WHERE i.inhparent = c.oid)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
		WHERE c.relname = 'fact_records'`).Scan(&relkind, &leafCount); err != nil {
		t.Fatalf("inspect fact_records partitioning: %v", err)
	}
	if relkind != "p" || leafCount != 8 {
		t.Fatalf("fact_records relkind=%q leaves=%d, want partitioned ('p') with 8 leaves", relkind, leafCount)
	}

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %.80q: %v", q, err)
		}
	}
	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	seedPartitionScope := func(scopeID, genID, sourceSystem string) {
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		      VALUES ($1, 'repository', $2, $1, $2, $1, $3, $3, 'active', $4) ON CONFLICT (scope_id) DO NOTHING`,
			scopeID, sourceSystem, now, genID)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		      VALUES ($1, $2, 'manual', $3, $3, 'active', $3) ON CONFLICT (generation_id) DO NOTHING`,
			genID, scopeID, now)
	}
	seedPartitionScope("prune-oci-scope", "prune-oci-gen", "oci_registry")
	seedPartitionScope("prune-aws-scope", "prune-aws-gen", "aws")
	seedPartitionScope("prune-git-scope", "prune-git-gen", "git")
	seedPartitionScope("prune-other-scope", "prune-other-gen", "other")

	// Seed rows across all 3 target partitions (with enough active identity +
	// non-identity background rows that the partial ordered index beats Seq
	// Scan + Sort for LIMIT 500) and all 5 pruned sibling partitions so every
	// leaf has non-empty statistics before EXPLAIN (ANALYZE, BUFFERS).
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-oci-' || i, 'prune-oci-scope', 'prune-oci-gen', 'oci_registry.image_tag_observation', 'sk-oci-' || i, '1.0.0', 'oci_registry', 0, 'reported', 'oci_registry', 'sfk-oci-' || i, $1::timestamptz + (i * interval '3 seconds'), $1, FALSE, '{}'::jsonb, fact_domain_family('oci_registry.image_tag_observation')
	      FROM generate_series(1, 2000) AS i`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-k8s-bg-' || i, 'prune-oci-scope', 'prune-oci-gen', 'kubernetes_live.pod_template', 'sk-k8s-bg-' || i, '1.0.0', 'kubernetes_live', 0, 'reported', 'kubernetes_live', 'sfk-k8s-bg-' || i, $1::timestamptz + (i * interval '1 second'), $1, FALSE, '{}'::jsonb, fact_domain_family('kubernetes_live.pod_template')
	      FROM generate_series(1, 2000) AS i`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-aws-' || i, 'prune-aws-scope', 'prune-aws-gen', 'aws_image_reference', 'sk-aws-' || i, '1.0.0', 'aws_cloud', 0, 'reported', 'aws', 'sfk-aws-' || i, $1::timestamptz + (i * interval '3 seconds') + interval '1 second', $1, FALSE, '{}'::jsonb, fact_domain_family('aws_image_reference')
	      FROM generate_series(1, 2000) AS i`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-aws-bg-' || i, 'prune-aws-scope', 'prune-aws-gen', 'aws_resource', 'sk-aws-bg-' || i, '1.0.0', 'aws_cloud', 0, 'reported', 'aws', 'sfk-aws-bg-' || i, $1::timestamptz + (i * interval '1 second'), $1, FALSE, '{}'::jsonb, fact_domain_family('aws_resource')
	      FROM generate_series(1, 2000) AS i`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-git-' || i, 'prune-git-scope', 'prune-git-gen', 'file', 'sk-git-' || i, '1.0.0', 'git', 0, 'reported', 'git', 'sfk-git-' || i, $1::timestamptz + (i * interval '3 seconds') + interval '2 seconds', $1, FALSE, '{"parsed_file_data":{"dockerfile_stages":[]}}'::jsonb, fact_domain_family('file')
	      FROM generate_series(1, 2000) AS i`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
	      SELECT 'prune-git-bg-' || i, 'prune-git-scope', 'prune-git-gen', 'file', 'sk-git-bg-' || i, '1.0.0', 'git', 0, 'reported', 'git', 'sfk-git-bg-' || i, $1::timestamptz + (i * interval '1 second'), $1, FALSE, '{}'::jsonb, fact_domain_family('file')
	      FROM generate_series(1, 2000) AS i`, now)
	for _, sibling := range []struct{ family, kind string }{
		{"documentation", "documentation_document"},
		{"identity_secrets", "aws_iam_principal"},
		{"operations", "incident.record"},
		{"reducer_derived", "reducer_container_image_identity"},
		{"supply_chain", "sbom.component"},
	} {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		      SELECT 'prune-sib-' || $1 || '-' || i, 'prune-other-scope', 'prune-other-gen', $2, 'sk-sib-' || $1 || '-' || i, '1.0.0', 'other', 0, 'reported', 'other', 'sfk-sib-' || $1 || '-' || i, $3::timestamptz + (i * interval '1 second'), $3, FALSE, '{}'::jsonb, fact_domain_family($2)
		      FROM generate_series(1, 30) AS i`, sibling.family, sibling.kind, now)
	}
	exec(`VACUUM ANALYZE fact_records, ingestion_scopes, scope_generations`)

	wantLeaves := []string{
		"fact_records_cloud_infra",
		"fact_records_code",
		"fact_records_kubernetes_runtime",
	}
	prunedLeaves := []string{
		"fact_records_documentation",
		"fact_records_identity_secrets",
		"fact_records_operations",
		"fact_records_reducer_derived",
		"fact_records_supply_chain",
	}
	assertOnlyTargetLeaves := func(name string, plan identityPartitionPlanAudit, wantIdxPrefix string) {
		t.Helper()
		if !slices.Equal(plan.factRelations, wantLeaves) {
			t.Fatalf("%s scanned fact_records relations = %v, want %v:\n%s", name, plan.factRelations, wantLeaves, plan.raw)
		}
		for _, forbidden := range prunedLeaves {
			if strings.Contains(plan.raw, forbidden) {
				t.Fatalf("%s plan still references pruned leaf %s:\n%s", name, forbidden, plan.raw)
			}
		}
		if len(plan.indexNames) != len(wantLeaves) {
			t.Fatalf("%s used indexes = %v, want 3 leaf indexes matching %s*:\n%s", name, plan.indexNames, wantIdxPrefix, plan.raw)
		}
		for _, idx := range plan.indexNames {
			if !strings.HasPrefix(idx, wantIdxPrefix) {
				t.Fatalf("%s used index %q, want prefix %q:\n%s", name, idx, wantIdxPrefix, plan.raw)
			}
		}
		if plan.seqScanOnFacts {
			t.Fatalf("%s fell back to Seq Scan on fact_records:\n%s", name, plan.raw)
		}
	}

	probePlan := explainIdentityPartitionPlanLive(t, ctx, sqlDB, probeIdentityEpochQuery)
	t.Logf("probeIdentityEpochQuery post-524 plan: relations=%v indexes=%v exec=%.3fms shared_hit=%d rows_filtered=%d",
		probePlan.factRelations, probePlan.indexNames, probePlan.executionTimeMS, probePlan.sharedHitBlocks, probePlan.rowsRemovedByFilter)
	assertOnlyTargetLeaves("probeIdentityEpochQuery", probePlan, "fact_records_identity_epoch_scope_gen_idx_")
	if probePlan.rowsRemovedByFilter != 0 {
		t.Fatalf("probeIdentityEpochQuery rows_filtered = %d, want 0:\n%s", probePlan.rowsRemovedByFilter, probePlan.raw)
	}
	for _, f := range probePlan.scopeGenFilters {
		if !strings.Contains(f, "domain_family") || strings.Contains(f, "fact_kind") || strings.Contains(f, "is_tombstone") {
			t.Fatalf("probeIdentityEpochQuery unexpected leaf filter %q (expected domain_family pruning predicate only):\n%s", f, probePlan.raw)
		}
	}

	pagePlan := explainIdentityPartitionPlanLive(t, ctx, sqlDB, listActiveContainerImageIdentityFactsQuery, nil, "", listFactsByKindPageSize)
	t.Logf("listActiveContainerImageIdentityFactsQuery post-524 plan: relations=%v indexes=%v exec=%.3fms shared_hit=%d has_sort=%t",
		pagePlan.factRelations, pagePlan.indexNames, pagePlan.executionTimeMS, pagePlan.sharedHitBlocks, pagePlan.hasSort)
	assertOnlyTargetLeaves("listActiveContainerImageIdentityFactsQuery", pagePlan, "fact_records_identity_epoch_idx_v2_")
	if pagePlan.hasSort {
		t.Fatalf("listActiveContainerImageIdentityFactsQuery introduced a Sort node:\n%s", pagePlan.raw)
	}

	// Pre-524 NULL-domain_family parity: in a rolled-back private schema with
	// unpartitioned nullable domain_family, both the epoch probe and page loader
	// must still return active NULL-family identity rows while excluding
	// superseded, tombstoned, and non-identity rows.
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin pre-524 parity tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	txExec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("tx exec %.80q: %v", q, err)
		}
	}
	txExec(`CREATE SCHEMA pre524_identity_null_parity`)
	txExec(`SET LOCAL search_path TO pre524_identity_null_parity`)
	txExec(`CREATE TABLE ingestion_scopes (
		scope_id TEXT PRIMARY KEY,
		active_generation_id TEXT NULL
	)`)
	txExec(`CREATE TABLE scope_generations (
		generation_id TEXT PRIMARY KEY,
		scope_id TEXT NOT NULL,
		status TEXT NOT NULL
	)`)
	txExec(`CREATE TABLE fact_records (
		fact_id TEXT PRIMARY KEY,
		scope_id TEXT NOT NULL,
		generation_id TEXT NOT NULL,
		fact_kind TEXT NOT NULL,
		domain_family TEXT NULL,
		stable_fact_key TEXT NOT NULL,
		schema_version TEXT NOT NULL DEFAULT '1.0.0',
		collector_kind TEXT NOT NULL DEFAULT 'test',
		fencing_token BIGINT NOT NULL DEFAULT 0,
		source_confidence TEXT NOT NULL DEFAULT 'reported',
		source_system TEXT NOT NULL,
		source_fact_key TEXT NOT NULL,
		source_uri TEXT NULL,
		source_record_id TEXT NULL,
		observed_at TIMESTAMPTZ NOT NULL,
		ingested_at TIMESTAMPTZ NOT NULL,
		is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
		payload JSONB NOT NULL DEFAULT '{}'::jsonb
	)`)
	txExec(`INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES ('s-null', 'g-active')`)
	txExec(`INSERT INTO scope_generations (generation_id, scope_id, status) VALUES ('g-active', 's-null', 'active'), ('g-old', 's-null', 'superseded')`)
	txExec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES
		('null-oci',  's-null', 'g-active', 'oci_registry.image_tag_observation', NULL,   'k1', 'oci_registry', 'k1', $1, $1, FALSE, '{}'::jsonb),
		('null-aws',  's-null', 'g-active', 'aws_image_reference',                NULL,   'k2', 'aws',          'k2', $1 + interval '1s', $1, FALSE, '{}'::jsonb),
		('null-git',  's-null', 'g-active', 'content_entity',                     NULL,   'k3', 'git',          'k3', $1 + interval '2s', $1, FALSE, '{"entity_metadata":{"container_images":["reg/app:1"]}}'::jsonb),
		('code-file', 's-null', 'g-active', 'file',                               'code', 'k4', 'git',          'k4', $1 + interval '3s', $1, FALSE, '{"parsed_file_data":{"dockerfile_stages":[]}}'::jsonb),
		('null-tomb', 's-null', 'g-active', 'oci_registry.image_tag_observation', NULL,   'k5', 'oci_registry', 'k5', $1 + interval '4s', $1, TRUE,  '{}'::jsonb),
		('null-old',  's-null', 'g-old',    'oci_registry.image_tag_observation', NULL,   'k6', 'oci_registry', 'k6', $1 + interval '5s', $1, FALSE, '{}'::jsonb),
		('null-repo', 's-null', 'g-active', 'repository',                         NULL,   'k7', 'git',          'k7', $1 + interval '6s', $1, FALSE, '{}'::jsonb)`,
		now)

	txQueryer := SQLTx{Tx: tx}
	nullEpoch, err := queryIdentityEpoch(ctx, txQueryer)
	if err != nil {
		t.Fatalf("pre-524 NULL-family queryIdentityEpoch: %v", err)
	}
	if nullEpoch.count != 4 {
		t.Fatalf("pre-524 NULL-family epoch count = %d, want 4", nullEpoch.count)
	}
	nullPages, err := listActiveContainerImageIdentityFactsPages(ctx, txQueryer)
	if err != nil {
		t.Fatalf("pre-524 NULL-family listActiveContainerImageIdentityFactsPages: %v", err)
	}
	gotIDs := make([]string, 0, len(nullPages))
	for _, env := range nullPages {
		gotIDs = append(gotIDs, env.FactID)
	}
	wantIDs := []string{"null-oci", "null-aws", "null-git", "code-file"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("pre-524 NULL-family loaded fact IDs = %v, want %v", gotIDs, wantIDs)
	}
}
