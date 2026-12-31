// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11830. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11830 disposable PostgreSQL 18 proof that ActiveScopeGenerationPartitionsQuery and ActiveRepositoryGenerationsQuery drop vulnerability_intelligence, repository_ref, and other non-relationship scope kinds in lockstep while keeping repository, account, and empty-kind scopes, that ListArgoCDGeneratorConfigFactRecords{First,Cursor}PageQuery drive bounded per-partition fact_records_scope_generation index lookups from config_repo_generations under both force_custom_plan and force_generic_plan (excluding populated cloud account scopes and @ref scopes while covering git-repository-scope: and non-prefixed repository/empty-kind scopes and failing the same check on the legacy unscoped query), and that ListKeyedCatalogAnchorRelationshipFactRecords{First,Cursor}PageQuery drive from relationship_reference_candidate_keys_tokens_gin_idx (without the retired #12920 trigram GIN) under both force_custom_plan and force_generic_plan; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const legacyUnscopedArgoCDConfigFirstPageQuery = backfill.LatestGenerationCTE + `
SELECT fact.fact_id
FROM fact_records AS fact
JOIN latest_generations AS latest
  ON latest.scope_id = fact.scope_id
 AND latest.generation_id = fact.generation_id
WHERE latest.generation_id IS NOT NULL
  AND fact.fact_kind IN ('content', 'file')
  AND fact.payload->>'repo_id' = ANY($1)
  AND (
        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
      )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

const legacyUnscopedAnchorFirstPageQuery = backfill.LatestGenerationCTE + `
SELECT fact.fact_id
FROM fact_records AS fact
JOIN latest_generations AS latest
  ON latest.scope_id = fact.scope_id
 AND latest.generation_id = fact.generation_id
WHERE latest.generation_id IS NOT NULL
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND lower(fact.payload::text) LIKE ANY($1)
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

func seedSkewedScopeFilterCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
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
SELECT 'vuln-' || g || '-' || k, 'vulnerability_intelligence:cve-' || g, 'gen-vuln-' || g, 'vulnerability.cve',
       fact_domain_family('vulnerability.cve'),
       'sk-v-' || g || '-' || k, 'vulnerability_intelligence', 'sfk-v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g, 'summary', repeat('v', 400))
FROM generate_series(1, 2000) g, generate_series(1, 5) k`, at)

	// 100 repository scopes (git-repository-scope:repo-NNNN) with 2 generations
	// (1 superseded, 1 active), 20 content/file facts and 30 content_entity facts each.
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
SELECT 'repo-fact-' || g, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v2', 'repository',
       fact_domain_family('repository'),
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

	// 10 populated cloud account scopes (5 GCP + 5 AWS), each with 150 non-content/file
	// cloud facts (plus 1 gcp_cloud_relationship fact per GCP scope) to verify
	// ActiveScopeGenerationPartitionsQuery retains account scopes while ArgoCD config
	// reload excludes them from config_repo_generations and scans zero account partitions.
	exec("cloud account scopes", `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'gcp:project:proj-' || g || ':relationship:global', 'account', 'gcp', 'proj-' || g, 'gcp', 'p0', $1::timestamptz, $1::timestamptz, 'active', 'gen-gcp-' || g FROM generate_series(1, 5) g
UNION ALL
SELECT 'aws:account:10000000000' || g, 'account', 'aws', '10000000000' || g, 'aws', 'p0', $1::timestamptz, $1::timestamptz, 'active', 'gen-aws-' || g FROM generate_series(1, 5) g`, at)
	exec("cloud account gens", `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-gcp-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'snapshot', $1::timestamptz, $1::timestamptz, 'active' FROM generate_series(1, 5) g
UNION ALL
SELECT 'gen-aws-' || g, 'aws:account:10000000000' || g, 'snapshot', $1::timestamptz, $1::timestamptz, 'active' FROM generate_series(1, 5) g`, at)
	exec("cloud account facts", `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'gcp-rel-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'gen-gcp-' || g, 'gcp_cloud_relationship',
       fact_domain_family('gcp_cloud_relationship'),
       'gcp-' || g, 'gcp', 'gcp-' || g, $1::timestamptz + (g || ' seconds')::interval, $1::timestamptz,
       jsonb_build_object('source_full_resource_name', 'svc-' || g, 'target_full_resource_name', 'payments-anchor-service') FROM generate_series(1, 5) g
UNION ALL
SELECT 'gcp-res-' || g || '-' || k, 'gcp:project:proj-' || g || ':relationship:global', 'gen-gcp-' || g, 'gcp_cloud_resource',
       fact_domain_family('gcp_cloud_resource'),
       'gcp-res-' || g || '-' || k, 'gcp', 'gcp-res-' || g || '-' || k, $1::timestamptz, $1::timestamptz,
       jsonb_build_object('project', 'proj-' || g, 'resource', 'res-' || k) FROM generate_series(1, 5) g, generate_series(1, 150) k
UNION ALL
SELECT 'aws-res-' || g || '-' || k, 'aws:account:10000000000' || g, 'gen-aws-' || g, 'aws_resource',
       fact_domain_family('aws_resource'),
       'aws-res-' || g || '-' || k, 'aws', 'aws-res-' || g || '-' || k, $1::timestamptz, $1::timestamptz,
       jsonb_build_object('account_id', '10000000000' || g, 'arn', 'arn:aws:s3:::bucket-' || g || '-' || k) FROM generate_series(1, 5) g, generate_series(1, 150) k`, at)

	// Additional non-relationship scopes (must be excluded), including a newer
	// KindRepositoryRef scope for repo-0001 observed 1 hour after the canonical
	// KindRepository scope, plus a non-prefixed repository scope (using empty
	// repo_id + graph_id fallback) and an empty scope_kind scope.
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

func queryFactIDs(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query fact ids: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan fact id: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("fact id rows: %v", err)
	}
	return ids
}

func explainPreparedPlanMode(t *testing.T, ctx context.Context, conn *sql.Conn, query, planCacheMode, execArgsSQL string) string {
	t.Helper()
	const stmtName = "stmt_11830_plan_proof"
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

var (
	argocdIndexScanLoopsRE = regexp.MustCompile(`Index Scan using (?:fact_records_scope_generation|fact_records_code_scope_id_generation_id_)[^\n]*loops=(\d+)`)
	factLeafSeqScanLineRE  = regexp.MustCompile(`Seq Scan on (fact_records(?:_[a-z_]+)?)\b[^\n]*`)
	nonZeroActualRowsRE    = regexp.MustCompile(`actual time=[^\n]*\brows=([1-9][0-9]*(?:\.[0-9]+)?|0\.[0-9]*[1-9][0-9]*)`)
)

func planSeqScansPopulatedFactLeaf(plan string, ownedLeaves ...string) bool {
	for _, m := range factLeafSeqScanLineRE.FindAllStringSubmatch(plan, -1) {
		line, rel := m[0], m[1]
		if strings.Contains(line, "(never executed)") {
			continue
		}
		if rel == "fact_records" {
			return true
		}
		for _, owned := range ownedLeaves {
			if rel == owned {
				return true
			}
		}
		if nonZeroActualRowsRE.MatchString(line) {
			return true
		}
	}
	return false
}

func checkScopedArgoCDPlan(plan string, maxLoops int) error {
	if planSeqScansPopulatedFactLeaf(plan, "fact_records_code") {
		return fmt.Errorf("plan Seq Scans fact_records or fact_records_code")
	}
	if strings.Contains(plan, "Bitmap Index Scan on fact_records") {
		return fmt.Errorf("plan executes a global Bitmap Index Scan on fact_records instead of per-partition lookups")
	}
	for _, want := range []string{
		"CTE config_repo_generations",
		"CTE Scan on config_repo_generations",
		"(scope_id = latest.scope_id)",
		"(generation_id = latest.generation_id)",
	} {
		if !strings.Contains(plan, want) {
			return fmt.Errorf("plan missing %q", want)
		}
	}
	if !strings.Contains(plan, "fact_records_scope_generation_idx") && !strings.Contains(plan, "fact_records_code_scope_id_generation_id_") {
		return fmt.Errorf("plan missing fact_records scope_generation index scan")
	}
	if strings.Contains(plan, "Seq Scan on scope_generations") {
		return fmt.Errorf("plan Seq Scans scope_generations")
	}
	m := argocdIndexScanLoopsRE.FindStringSubmatch(plan)
	if len(m) != 2 {
		return fmt.Errorf("plan missing loops count on fact_records scope_generation Index Scan")
	}
	loops, err := strconv.Atoi(m[1])
	if err != nil || loops <= 0 || loops > maxLoops {
		return fmt.Errorf("fact_records scope_generation Index Scan loops=%d, want 1..%d (cloud account scopes must not be scanned)", loops, maxLoops)
	}
	return nil
}

func assertPreparedPlans(t *testing.T, ctx context.Context, conn *sql.Conn, specs [][3]string, check func(string) error) {
	t.Helper()
	for _, s := range specs {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := explainPreparedPlanMode(t, ctx, conn, s[1], mode, s[2])
			t.Logf("%s (%s):\n%s", s[0], mode, plan)
			if err := check(plan); err != nil {
				t.Fatalf("%s (%s) failed plan assertion: %v\n%s", s[0], mode, err, plan)
			}
		}
	}
}

func checkAnchorGINPlan(plan string) error {
	if planSeqScansPopulatedFactLeaf(plan, "fact_records_code", "fact_records_cloud_infra") {
		return fmt.Errorf("plan Seq Scans fact_records or a populated leaf")
	}
	if strings.Contains(plan, "fact_records_anchor_payload_trgm_idx") {
		return fmt.Errorf("plan referenced retired fact_records_anchor_payload_trgm_idx")
	}
	if !strings.Contains(plan, "relationship_reference_candidate_keys_tokens_gin_idx") {
		return fmt.Errorf("plan did not use relationship_reference_candidate_keys_tokens_gin_idx")
	}
	return nil
}

func TestBackfillScopeKindFilterAndArgoCDConfigScopeLiveProof(t *testing.T) {
	dsn := backfillBoundsProofDSN(t)
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE"), 10*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		},
	)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	seedSkewedScopeFilterCorpus(t, ctx, database)
	adapter := &postgres.InstrumentedDB{Inner: postgres.SQLDB{DB: database}, StoreName: "reducer"}

	// 1. Partition enumeration: all 112 seeded relationship-eligible scopes
	// (100 repo + 10 cloud account + 1 custom + 1 empty-kind) must be returned
	// and all 2,007 seeded non-relationship scopes must be filtered out.
	partitions, err := backfill.LoadActiveScopeGenerationPartitions(ctx, adapter)
	if err != nil {
		t.Fatalf("LoadActiveScopeGenerationPartitions: %v", err)
	}
	nonAnchorCount, accountCount, repoCount := 0, 0, 0
	seenCustom, seenEmptyKind := false, false
	for _, p := range partitions {
		if strings.HasPrefix(p.ScopeID, "vulnerability_intelligence:") ||
			strings.HasPrefix(p.ScopeID, "cicd:") ||
			strings.HasPrefix(p.ScopeID, "k8s:") ||
			strings.HasPrefix(p.ScopeID, "tfstate:") ||
			strings.HasPrefix(p.ScopeID, "docs:") ||
			strings.Contains(p.ScopeID, "@feature") ||
			strings.Contains(p.ScopeID, "@release") {
			t.Fatalf("non-relationship partition leaked into backfill: %+v", p)
		}
		if p.ScopeID == "eshu:global" || p.ScopeID == "synthetic:advisory-groups" {
			continue
		}
		nonAnchorCount++
		switch {
		case strings.HasPrefix(p.ScopeID, scope.GitRepositoryScopePrefix):
			repoCount++
		case strings.HasPrefix(p.ScopeID, "gcp:project:") || strings.HasPrefix(p.ScopeID, "aws:account:"):
			accountCount++
		case p.ScopeID == "git:custom-config":
			seenCustom = true
		case p.ScopeID == "synthetic:empty-kind":
			seenEmptyKind = true
		}
	}
	if nonAnchorCount != 112 || repoCount != 100 || accountCount != 10 || !seenCustom || !seenEmptyKind {
		t.Fatalf("partitions mismatch: nonAnchor=%d repo=%d account=%d custom=%v emptyKind=%v (want 112/100/10/true/true)",
			nonAnchorCount, repoCount, accountCount, seenCustom, seenEmptyKind)
	}
	partPlan := explainBoundsShape(t, ctx, database, backfill.ActiveScopeGenerationPartitionsQuery)
	t.Logf("ActiveScopeGenerationPartitionsQuery plan:\n%s", partPlan)

	// 1b. ActiveRepositoryGenerationsQuery parity with ActiveScopeGenerationPartitionsQuery:
	// when a newer KindRepositoryRef scope exists for repo-0001,
	// ActiveRepositoryGenerationsQuery must still resolve the canonical
	// KindRepository scope so snapshotGenerations and currentGenerations agree.
	partitionSet := make(map[string]string, len(partitions))
	for _, p := range partitions {
		partitionSet[p.ScopeID] = p.GenerationID
	}
	repoGens, err := backfill.LoadActiveRepositoryGenerations(ctx, adapter)
	if err != nil {
		t.Fatalf("LoadActiveRepositoryGenerations: %v", err)
	}
	repo0001Gen, ok := repoGens["repo-0001"]
	if !ok {
		t.Fatal("LoadActiveRepositoryGenerations missing repo-0001")
	}
	if repo0001Gen.ScopeID != "git-repository-scope:repo-0001" || repo0001Gen.GenerationID != "gen-repo-1-v2" {
		t.Fatalf("LoadActiveRepositoryGenerations[repo-0001] = %+v, want canonical KindRepository scope git-repository-scope:repo-0001 / gen-repo-1-v2 (not @release)", repo0001Gen)
	}
	for repoID, identity := range repoGens {
		snapGen, inSnap := partitionSet[identity.ScopeID]
		if !inSnap || snapGen != identity.GenerationID {
			t.Fatalf("repo %s resolved to (%s, %s) which is absent from ActiveScopeGenerationPartitionsQuery (snap=%q, ok=%v)",
				repoID, identity.ScopeID, identity.GenerationID, snapGen, inSnap)
		}
	}

	// 2. ArgoCD config reload: parity vs legacy unscoped query (excluding @release) + indexed plan.
	_, _ = backfill.BackfillArgoCDManifestScopeIndex(ctx, adapter, 5000)
	_, _ = database.ExecContext(ctx, `ANALYZE argocd_manifest_scope_index`)
	configRepos := []string{"repo-0001", "repo-0002", "repo-0003", "repo-0004", "repo-0005", "repo-custom-config"}
	rawLegacyConfigIDs := queryFactIDs(t, ctx, database, legacyUnscopedArgoCDConfigFirstPageQuery, configRepos, 5000)
	wantConfigIDs := make([]string, 0, len(rawLegacyConfigIDs))
	for _, id := range rawLegacyConfigIDs {
		if id == "cfg-ref-release-yaml" {
			continue
		}
		wantConfigIDs = append(wantConfigIDs, id)
	}
	if len(wantConfigIDs) != 21 {
		t.Fatalf("canonical config query returned %d rows, want 21 (5*4 + 1 custom)", len(wantConfigIDs))
	}
	loadedConfig, err := backfill.LoadArgoCDGeneratorConfigFacts(ctx, adapter, configRepos)
	if err != nil {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts: %v", err)
	}
	gotConfigIDs := make([]string, 0, len(loadedConfig))
	for _, env := range loadedConfig {
		gotConfigIDs = append(gotConfigIDs, env.FactID)
	}
	if !reflect.DeepEqual(gotConfigIDs, wantConfigIDs) {
		t.Fatalf("config fact IDs mismatch:\ngot:  %v\nwant: %v", gotConfigIDs, wantConfigIDs)
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn for prepared plan proof: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Verify cursor-page row parity on ArgoCD config reload after the 10th row.
	cursorRow := loadedConfig[9]
	cursorRows, err := database.QueryContext(ctx,
		backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		configRepos, cursorRow.ObservedAt, cursorRow.FactID, 5000)
	if err != nil {
		t.Fatalf("ArgoCD cursor page query: %v", err)
	}
	var gotCursorConfigIDs []string
	for cursorRows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(cursorRows)
		if scanErr != nil {
			_ = cursorRows.Close()
			t.Fatalf("scan ArgoCD cursor row: %v", scanErr)
		}
		gotCursorConfigIDs = append(gotCursorConfigIDs, env.FactID)
	}
	_ = cursorRows.Close()
	if !reflect.DeepEqual(gotCursorConfigIDs, wantConfigIDs[10:]) {
		t.Fatalf("ArgoCD cursor page mismatch:\ngot:  %v\nwant: %v", gotCursorConfigIDs, wantConfigIDs[10:])
	}

	const configReposSQL = "ARRAY['repo-0001','repo-0002','repo-0003','repo-0004','repo-0005','repo-custom-config']::text[]"
	configCursorSQL := fmt.Sprintf("%s, '%s'::timestamptz, '%s'::text, 5000",
		configReposSQL, cursorRow.ObservedAt.UTC().Format(time.RFC3339Nano), cursorRow.FactID)

	// Expected ArgoCD probes: 7 partitions (5 prefixed target repos + 1
	// non-prefixed repository scope + 1 empty-kind scope) x 2 fact kinds
	// ('content', 'file') = 14. All 10 populated cloud account scopes and
	// bootstrap singletons must be excluded.
	const maxExpectedArgoCDLoops = 14
	checkArgoCD := func(plan string) error { return checkScopedArgoCDPlan(plan, maxExpectedArgoCDLoops) }
	legacyConfigPlan := explainPreparedPlanMode(t, ctx, conn,
		legacyUnscopedArgoCDConfigFirstPageQuery, "force_custom_plan", configReposSQL+", 5000")
	t.Logf("ArgoCD config BEFORE plan (custom):\n%s", legacyConfigPlan)
	if err := checkArgoCD(legacyConfigPlan); err == nil {
		t.Fatalf("false-green guard failed: BEFORE legacy ArgoCD plan unexpectedly satisfied checkScopedArgoCDPlan:\n%s", legacyConfigPlan)
	}
	assertPreparedPlans(t, ctx, conn, [][3]string{
		{"ArgoCD FirstPage", backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery, configReposSQL + ", 5000"},
		{"ArgoCD CursorPage", backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery, configCursorSQL},
	}, checkArgoCD)

	// 3. Anchor-scoped load: populate relationship_reference_candidate_keys v3
	// through the production key refresher, prove parity vs legacy unscoped
	// query, and verify keyed GIN index plans on BOTH FirstPage and CursorPage
	// under BOTH custom and generic plans after #12920 retired
	// fact_records_anchor_payload_trgm_idx.
	keyRows, err := database.QueryContext(ctx, `
SELECT
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload
FROM fact_records AS fact
WHERE fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE
ORDER BY fact.fact_id ASC`)
	if err != nil {
		t.Fatalf("load relationship facts for v3 key population: %v", err)
	}
	var relEnvelopes []facts.Envelope
	for keyRows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(keyRows)
		if scanErr != nil {
			_ = keyRows.Close()
			t.Fatalf("scan relationship fact: %v", scanErr)
		}
		relEnvelopes = append(relEnvelopes, env)
	}
	if err := keyRows.Err(); err != nil {
		_ = keyRows.Close()
		t.Fatalf("iterate relationship facts: %v", err)
	}
	_ = keyRows.Close()
	// The sidecar is written at fact-commit time by the ingestion store through
	// factkeys.RefreshRelationshipReferenceCandidateKeys; FactStore.UpsertFacts
	// never wrote it. Run the production refresher over the loaded envelopes.
	for start := 0; start < len(relEnvelopes); start += 500 {
		end := min(start+500, len(relEnvelopes))
		if err := factkeys.RefreshRelationshipReferenceCandidateKeys(ctx, postgres.SQLDB{DB: database}, relEnvelopes[start:end]); err != nil {
			t.Fatalf("RefreshRelationshipReferenceCandidateKeys[%d:%d]: %v", start, end, err)
		}
	}
	if _, err := database.ExecContext(ctx, `ANALYZE relationship_reference_candidate_keys`); err != nil {
		t.Fatalf("analyze relationship_reference_candidate_keys: %v", err)
	}

	likeTerms := []string{"%payments-anchor-service%"}
	wantAnchorIDs := queryFactIDs(t, ctx, database, legacyUnscopedAnchorFirstPageQuery, likeTerms, 5000)
	if len(wantAnchorIDs) != 6 {
		t.Fatalf("legacy anchor query returned %d rows, want 6 (1 git content + 5 GCP)", len(wantAnchorIDs))
	}
	catalog := []relationships.CatalogEntry{
		{RepoID: "repo-target", Aliases: []string{"repo-target", "payments-anchor-service"}},
	}
	loadedAnchor, _, err := backfill.LoadAnchorScopedRelationshipFactsBudget(
		ctx, adapter, catalog, catalog, backfill.RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("LoadAnchorScopedRelationshipFactsBudget: %v", err)
	}
	gotAnchorIDs := make([]string, 0, len(loadedAnchor))
	for _, env := range loadedAnchor {
		gotAnchorIDs = append(gotAnchorIDs, env.FactID)
	}
	if !reflect.DeepEqual(gotAnchorIDs, wantAnchorIDs) {
		t.Fatalf("anchor fact IDs mismatch:\ngot:  %v\nwant: %v", gotAnchorIDs, wantAnchorIDs)
	}

	const anchorTokensSQL = "ARRAY['payments-anchor-service']::text[]"
	anchorCursorRow := loadedAnchor[1]
	anchorCursorSQL := fmt.Sprintf("%s, '%s'::timestamptz, '%s'::text, 5000",
		anchorTokensSQL, anchorCursorRow.ObservedAt.UTC().Format(time.RFC3339Nano), anchorCursorRow.FactID)
	assertPreparedPlans(t, ctx, conn, [][3]string{
		{"Anchor FirstPage", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, anchorTokensSQL + ", 5000"},
		{"Anchor CursorPage", backfill.ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery, anchorCursorSQL},
	}, checkAnchorGINPlan)
}
