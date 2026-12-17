// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openArgoCDScopeIndexLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DSN"))
		if dsn == "" {
			t.Skip("set ESHU_POSTGRES_DSN (or ESHU_BACKFILL_BOUNDS_PROOF_DSN with ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1) to run the #11942 ArgoCD manifest scope index live proof")
		}
		if os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE") != "1" {
			t.Fatalf("refuse ESHU_BACKFILL_BOUNDS_PROOF_DSN without ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1")
		}
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "argocd_scope_index", applyArgoCDScopeIndexLiveSchema)
	database.SetMaxOpenConns(8)
	database.SetMaxIdleConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func applyArgoCDScopeIndexLiveSchema(ctx context.Context, database *sql.DB) error {
	for _, name := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_records",
		"fact_records_domain_family_additive",
		"fact_records_domain_family_fact_id_uniq",
		"fact_work_items",
		"relationship_tables",
		"deferred_backfill_partition_memo",
		"relationship_reference_candidate_keys",
		"reducer_work_item_reopened_at",
		"package_manifest_consumption_keys",
		"package_registry_identity_keys",
		"scope_generations_delta_baseline_commit_sha",
		"scope_generations_projection_write_started_at",
		"repository_retirements",
		"scope_generations_delta_union_base_commit_sha",
		"relationship_lookup_keys",
		"relationship_reference_candidate_keys_reference_tokens",
		"fact_records_keyset_index",
		"fact_records_anchor_payload_trgm_idx",
		"fact_work_items_replay_attempt_baseline",
		"fact_work_items_last_requeue_reason",
		"scope_generations_committed_lsn",
		"argocd_manifest_scope_index",
	} {
		if _, err := database.ExecContext(ctx, postgres.MigrationSQL(name)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

func argoCDSeedLiveScopeGen(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, scopeKind, genID, status string,
	activePtr sql.NullString,
	at time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, 'git', $1, 'git', 'p0', $3, $3, 'active', $4)`, scopeID, scopeKind, at, activePtr); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, $4)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

func argoCDSeedSkewedScopeFilterCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	// 2,000 vulnerability_intelligence scopes with vulnerability.cve facts.
	exec("vuln scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vulnerability_intelligence:cve-' || g, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'gen-vuln-' || g
FROM generate_series(1, 2000) g`, at)
	exec("vuln gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-vuln-' || g, 'vulnerability_intelligence:cve-' || g, 'snapshot', $1, $1, 'active'
FROM generate_series(1, 2000) g`, at)
	exec("vuln facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'vuln-' || g || '-' || k, 'vulnerability_intelligence:cve-' || g, 'gen-vuln-' || g, 'vulnerability.cve', fact_domain_family('vulnerability.cve'),
       'sk-v-' || g || '-' || k, 'vulnerability_intelligence', 'sfk-v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g, 'summary', repeat('v', 400))
FROM generate_series(1, 2000) g, generate_series(1, 5) k`, at)

	// 100 repository scopes with 2 generations (1 superseded, 1 active), 20 content/file facts and 30 content_entity facts each.
	exec("repo scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'repository', 'git', 'repo-' || LPAD(g::text, 4, '0'), 'git', 'p0', $1, $1, 'active', 'gen-repo-' || g || '-v2',
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'))
FROM generate_series(1, 100) g`, at)
	exec("repo gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-repo-' || g || '-v1', 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded'
FROM generate_series(1, 100) g
UNION ALL
SELECT 'gen-repo-' || g || '-v2', 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'snapshot', $1::timestamptz, $1::timestamptz, 'active'
FROM generate_series(1, 100) g`, at)
	exec("repo facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-fact-' || g, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v2', 'repository', fact_domain_family('repository'),
       'repo-' || g, 'git', 'repo-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'name', 'service-' || g)
FROM generate_series(1, 100) g`, at)
	exec("repo content/file facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-cf-' || g || '-v' || v || '-' || LPAD(k::text, 2, '0'),
       'git-repository-scope:repo-' || LPAD(g::text, 4, '0'),
       'gen-repo-' || g || '-v' || v,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END,
       fact_domain_family(CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END),
       'cf-' || g || '-' || k, 'git', 'cf-' || g || '-' || k,
       $1::timestamptz + ((g * 100 + k) || ' milliseconds')::interval, $1::timestamptz,
       jsonb_build_object(
           'repo_id', 'repo-' || LPAD(g::text, 4, '0'),
           'content_path', CASE WHEN k <= 4 THEN 'apps/svc-' || k || '/config.yaml' ELSE 'src/file-' || k || '.go' END,
           'content_body', CASE WHEN g = 1 AND k = 5 THEN 'uses payments-anchor-service' ELSE repeat('x', 800) END
       )
FROM generate_series(1, 100) g, generate_series(1, 2) v, generate_series(1, 20) k`, at)
	exec("repo content_entity facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-ent-' || g || '-' || k,
       'git-repository-scope:repo-' || LPAD(g::text, 4, '0'),
       'gen-repo-' || g || '-v2',
       'content_entity', fact_domain_family('content_entity'), 'ent-' || g || '-' || k, 'git', 'ent-' || g || '-' || k, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'entity_name', 'Fn' || k)
FROM generate_series(1, 100) g, generate_series(1, 30) k`, at)

	// 10 populated cloud account scopes (5 GCP + 5 AWS).
	exec("cloud account scopes", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'gcp:project:proj-' || g || ':relationship:global', 'account', 'gcp', 'proj-' || g, 'gcp', 'p0', $1::timestamptz, $1::timestamptz, 'active', 'gen-gcp-' || g FROM generate_series(1, 5) g
UNION ALL
SELECT 'aws:account:10000000000' || g, 'account', 'aws', '10000000000' || g, 'aws', 'p0', $1::timestamptz, $1::timestamptz, 'active', 'gen-aws-' || g FROM generate_series(1, 5) g`, at)
	exec("cloud account gens", `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-gcp-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'snapshot', $1::timestamptz, $1::timestamptz, 'active' FROM generate_series(1, 5) g
UNION ALL
SELECT 'gen-aws-' || g, 'aws:account:10000000000' || g, 'snapshot', $1::timestamptz, $1::timestamptz, 'active' FROM generate_series(1, 5) g`, at)
	exec("cloud account facts", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'gcp-rel-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'gen-gcp-' || g, 'gcp_cloud_relationship', fact_domain_family('gcp_cloud_relationship'),
       'gcp-' || g, 'gcp', 'gcp-' || g, $1::timestamptz + (g || ' seconds')::interval, $1::timestamptz,
       jsonb_build_object('source_full_resource_name', 'svc-' || g, 'target_full_resource_name', 'payments-anchor-service') FROM generate_series(1, 5) g
UNION ALL
SELECT 'gcp-res-' || g || '-' || k, 'gcp:project:proj-' || g || ':relationship:global', 'gen-gcp-' || g, 'gcp_cloud_resource', fact_domain_family('gcp_cloud_resource'),
       'gcp-res-' || g || '-' || k, 'gcp', 'gcp-res-' || g || '-' || k, $1::timestamptz, $1::timestamptz,
       jsonb_build_object('project', 'proj-' || g, 'resource', 'res-' || k) FROM generate_series(1, 5) g, generate_series(1, 150) k
UNION ALL
SELECT 'aws-res-' || g || '-' || k, 'aws:account:10000000000' || g, 'gen-aws-' || g, 'aws_resource', fact_domain_family('aws_resource'),
       'aws-res-' || g || '-' || k, 'aws', 'aws-res-' || g || '-' || k, $1::timestamptz, $1::timestamptz,
       jsonb_build_object('account_id', '10000000000' || g, 'arn', 'arn:aws:s3:::bucket-' || g || '-' || k) FROM generate_series(1, 5) g, generate_series(1, 150) k`, at)

	exec("extra scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('cicd:run-1', 'ci_cd_run', 'synthetic', 'cicd:run-1', 'synthetic', 'p0', $1, $1, 'active', 'gen-cicd:run-1'),
       ('k8s:cluster-1', 'cluster', 'synthetic', 'k8s:cluster-1', 'synthetic', 'p0', $1, $1, 'active', 'gen-k8s:cluster-1'),
       ('git-repository-scope:repo-0001@feature', 'repository_ref', 'git', 'repo-0001@feature', 'git', 'p0', $1, $1, 'active', 'gen-repo-0001@feature'),
       ('tfstate:snap-1', 'state_snapshot', 'synthetic', 'tfstate:snap-1', 'synthetic', 'p0', $1, $1, 'active', 'gen-tfstate:snap-1'),
       ('docs:source-1', 'documentation_source', 'synthetic', 'docs:source-1', 'synthetic', 'p0', $1, $1, 'active', 'gen-docs:source-1'),
       ('git-repository-scope:repo-0001@release', 'repository_ref', 'git', 'repo-0001@release', 'git', 'p0', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'active', 'gen-repo-0001-release'),
       ('git:custom-config', 'repository', 'git', 'custom-config', 'git', 'p0', $1, $1, 'active', 'gen-custom-config'),
       ('synthetic:empty-kind', '', 'synthetic', 'empty-kind', 'synthetic', 'p0', $1, $1, 'active', 'gen-empty-kind')`, at)
	exec("extra gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-cicd:run-1', 'cicd:run-1', 'snapshot', $1, $1, 'active'),
       ('gen-k8s:cluster-1', 'k8s:cluster-1', 'snapshot', $1, $1, 'active'),
       ('gen-repo-0001@feature', 'git-repository-scope:repo-0001@feature', 'snapshot', $1, $1, 'active'),
       ('gen-tfstate:snap-1', 'tfstate:snap-1', 'snapshot', $1, $1, 'active'),
       ('gen-docs:source-1', 'docs:source-1', 'snapshot', $1, $1, 'active'),
       ('gen-repo-0001-release', 'git-repository-scope:repo-0001@release', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'active'),
       ('gen-custom-config', 'git:custom-config', 'snapshot', $1, $1, 'active'),
       ('gen-empty-kind', 'synthetic:empty-kind', 'snapshot', $1, $1, 'active')`, at)
	exec("extra facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('repo-ref-fact-release', 'git-repository-scope:repo-0001@release', 'gen-repo-0001-release', 'repository', fact_domain_family('repository'), 'rr-rel', 'git', 'rr-rel', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', '{"repo_id":"repo-0001","name":"service-1"}'::jsonb),
       ('cfg-ref-release-yaml', 'git-repository-scope:repo-0001@release', 'gen-repo-0001-release', 'content', fact_domain_family('content'), 'cr-rel', 'git', 'cr-rel', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', '{"repo_id":"repo-0001","content_path":"apps/release/config.yaml","content_body":"ref-only-config"}'::jsonb),
       ('repo-custom-fact', 'git:custom-config', 'gen-custom-config', 'repository', fact_domain_family('repository'), 'rc', 'git', 'rc', $1::timestamptz, $1::timestamptz, '{"repo_id":"","graph_id":"repo-custom-config","name":"custom-config"}'::jsonb),
       ('cfg-custom-yaml', 'git:custom-config', 'gen-custom-config', 'content', fact_domain_family('content'), 'cc', 'git', 'cc', $1::timestamptz + interval '10 seconds', $1::timestamptz, '{"repo_id":"repo-custom-config","content_path":"services/prod/config.yaml","content_body":"addon: payments"}'::jsonb)`, at)

	exec("analyze", `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;`)
}

func argoCDSeed11918Partitions(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)
	seeds := []struct{ scopeID, scopeKind, genID, factKind, payload string }{
		{"git-repository-scope:repo-argo-url", "repository", "gen-argo-url", "content", `{"repo_id":"repo-argo-url","content":"apiVersion: ArgoProj.IO/v1alpha1\nkind: ApplicationSet"}`},
		{"git-repository-scope:repo-argo-appset", "repository", "gen-argo-appset", "file", `{"repo_id":"repo-argo-appset","parsed_file_data":{"argocd_applicationsets":[{"name":"appset-1"}],"argocd_applications":[]}}`},
		{"git-repository-scope:repo-argo-app", "repository", "gen-argo-app", "file", `{"repo_id":"repo-argo-app","parsed_file_data":{"argocd_applicationsets":null,"argocd_applications":[{"name":"app-1"}]}}`},
		{"git-repository-scope:repo-argo-artifact", "repository", "gen-argo-artifact", "content", `{"repo_id":"repo-argo-artifact","artifact_type":"ArgoCD","content":"plain"}`},
		{"gcp:project:argo-gcp:relationship:global", "account", "gen-argo-gcp", "gcp_cloud_relationship", `{"source_full_resource_name":"svc","target_full_resource_name":"argoproj.io/app"}`},
		{"git-repository-scope:repo-nonargo-empty", "repository", "gen-nonargo-empty", "file", `{"repo_id":"repo-nonargo-empty","artifact_type":"terraform","parsed_file_data":{"argocd_applications":[],"argocd_applicationsets":null}}`},
		{"git-repository-scope:repo-nonargo-scalar", "repository", "gen-nonargo-scalar", "file", `{"repo_id":"repo-nonargo-scalar","parsed_file_data":{"argocd_applications":"scalar","argocd_applicationsets":42}}`},
		{"git-repository-scope:repo-argo-superseded", "repository", "gen-argo-sup-v2", "file", `{"repo_id":"repo-argo-superseded","parsed_file_data":{"argocd_applications":[]}}`},
		{"git-repository-scope:repo-pinned-older", "repository", "gen-pinned-v1", "file", `{"repo_id":"repo-pinned-older","parsed_file_data":{"argocd_applications":[]}}`},
	}
	for i, s := range seeds {
		argoCDSeedLiveScopeGen(t, ctx, database, s.scopeID, s.scopeKind, s.genID, "active", sql.NullString{String: s.genID, Valid: true}, at)
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'git', $1, $5, $5, $6::jsonb)`,
			fmt.Sprintf("f11918-%d", i), s.scopeID, s.genID, s.factKind, at, s.payload); err != nil {
			t.Fatalf("seed fact %s: %v", s.genID, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ('gen-argo-sup-v1', 'git-repository-scope:repo-argo-superseded', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded')`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 VALUES ('f11918-sup-argo', 'git-repository-scope:repo-argo-superseded', 'gen-argo-sup-v1', 'content', fact_domain_family('content'), 'f-sup', 'git', 'f-sup', $1, $1, '{"content":"argoproj.io/v1alpha1"}'::jsonb)`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ('gen-pinned-v2-pending', 'git-repository-scope:repo-pinned-older', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'pending')`,
	} {
		if _, err := database.ExecContext(ctx, stmt, at); err != nil {
			t.Fatalf("seed extra 11918 row: %v", err)
		}
	}
	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records;`); err != nil {
		t.Fatalf("analyze 11918: %v", err)
	}
}

func argoCDAssertSymmetricExceptAllZero(t *testing.T, ctx context.Context, database *sql.DB, label, leftQuery, rightQuery string, args ...any) {
	t.Helper()
	left := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(leftQuery), ";"))
	right := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rightQuery), ";"))
	var leftOnly, rightOnly int
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM (("+left+") EXCEPT ALL ("+right+")) AS d", args...).Scan(&leftOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (left-right): %v", label, err)
	}
	if err := database.QueryRowContext(ctx, "SELECT count(*) FROM (("+right+") EXCEPT ALL ("+left+")) AS d", args...).Scan(&rightOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (right-left): %v", label, err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: left_only=%d right_only=%d (want 0/0)", label, leftOnly, rightOnly)
	}
}

func argoCDExplainBoundsShape(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain page shape: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return plan.String()
}

func argoCDExplainPreparedPlanMode(t *testing.T, ctx context.Context, conn *sql.Conn, query, planCacheMode, execArgsSQL string) string {
	t.Helper()
	const stmtName = "stmt_11942_plan_proof"
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("prepare (%s): %v", planCacheMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin (%s): %v", planCacheMode, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planCacheMode, err)
	}
	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) EXECUTE "+stmtName+"("+execArgsSQL+")")
	if err != nil {
		t.Fatalf("explain execute (%s): %v", planCacheMode, err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return plan.String()
}

func argoCDAssertPreparedPlans(t *testing.T, ctx context.Context, conn *sql.Conn, specs [][3]string, check func(string) error) {
	t.Helper()
	for _, s := range specs {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := argoCDExplainPreparedPlanMode(t, ctx, conn, s[1], mode, s[2])
			t.Logf("%s (%s):\n%s", s[0], mode, plan)
			if err := check(plan); err != nil {
				t.Fatalf("%s (%s) failed plan assertion: %v\n%s", s[0], mode, err, plan)
			}
		}
	}
}

func argoCDCountRows(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("countRows(%s): %v", query, err)
	}
	return n
}
