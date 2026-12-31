// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const legacy11986ExcludedKindsSQL = `'ci_cd_run', 'cluster', 'container_registry_repository', 'documentation_source', 'event_trigger', 'jira_site', 'package_registry', 'pagerduty_account', 'region', 'repository_ref', 'sbom_attestation', 'scanner_worker', 'security_alert', 'state_snapshot', 'vault_cluster', 'vulnerability_intelligence'`

const legacy11986ArgoCDFirstPageQuery = backfill.LatestGenerationCTE + `
SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind
FROM fact_records AS fact
JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
WHERE latest.generation_id IS NOT NULL
  AND (scope.scope_kind IN ('repository', '') OR scope.scope_kind IS NULL)
  AND fact.fact_kind IN ('content', 'file') AND fact.payload->>'repo_id' = ANY($1)
  AND (lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json')
ORDER BY fact.observed_at ASC, fact.fact_id ASC LIMIT $2`

const legacy11986RepoScopeResolverQuery = backfill.LatestGenerationCTE + `
SELECT DISTINCT ON (repo_id) repo_id, fact.scope_id, fact.generation_id
FROM (
    SELECT COALESCE(fact.payload->>'repo_id', fact.payload->>'graph_id', fact.payload->>'name', '') AS repo_id,
           fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
    JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
    WHERE fact.fact_kind = 'repository' AND (scope.scope_kind IS DISTINCT FROM 'repository_ref')
) AS fact
WHERE repo_id = ANY($1)
ORDER BY repo_id, observed_at DESC, fact_id DESC`

const legacy11986RepoFreshnessResolveQuery = backfill.LatestGenerationCTE + `
SELECT resolved.scope_id, resolved.generation_id
FROM (
    SELECT COALESCE(fact.payload->>'repo_id', fact.payload->>'graph_id', fact.payload->>'name', '') AS repo_id,
           fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
    JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
    WHERE fact.fact_kind = 'repository' AND (scope.scope_kind IS DISTINCT FROM 'repository_ref')
) AS resolved
WHERE resolved.repo_id = $1
ORDER BY resolved.observed_at DESC, resolved.fact_id DESC LIMIT 1`

const legacy11986AnchorFirstPageQuery = backfill.LatestGenerationCTE + `
SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind
FROM fact_records AS fact
JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
WHERE latest.generation_id IS NOT NULL
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND lower(fact.payload::text) LIKE ANY($1)
ORDER BY fact.observed_at ASC, fact.fact_id ASC LIMIT $2`

const legacy11986ActivePartitionsQuery = backfill.LatestGenerationCTE + `
SELECT latest.scope_id, latest.generation_id
FROM latest_generations AS latest
LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = latest.scope_id
WHERE latest.generation_id IS NOT NULL
  AND (scope.scope_kind NOT IN (` + legacy11986ExcludedKindsSQL + `) OR scope.scope_kind IS NULL)
ORDER BY latest.scope_id, latest.generation_id`

const legacy11986CatalogBaselineQuery = backfill.LatestGenerationCTE + `,
owed_latest_memo AS (
    SELECT DISTINCT ON (memo.scope_id) memo.scope_id, memo.catalog_fingerprint
    FROM deferred_backfill_partition_memo AS memo WHERE memo.scope_id = ANY($2)
    ORDER BY memo.scope_id, memo.committed_at DESC, memo.generation_id DESC
)
SELECT
    EXISTS (SELECT 1 FROM deferred_backfill_partition_memo AS memo JOIN latest_generations AS latest ON latest.scope_id = memo.scope_id AND latest.generation_id = memo.generation_id) OR EXISTS (SELECT 1 FROM owed_latest_memo),
    EXISTS (SELECT 1 FROM deferred_backfill_partition_memo AS memo JOIN latest_generations AS latest ON latest.scope_id = memo.scope_id AND latest.generation_id = memo.generation_id WHERE memo.catalog_fingerprint <> $1) OR EXISTS (SELECT 1 FROM owed_latest_memo WHERE catalog_fingerprint <> $1)`

const legacy11986ActiveRepoGensQuery = backfill.LatestGenerationCTE + `
SELECT DISTINCT ON (repo_id) repo_id, fact.scope_id, fact.generation_id
FROM (
    SELECT COALESCE(NULLIF(BTRIM(fact.payload->>'repo_id'), ''), NULLIF(BTRIM(fact.payload->>'graph_id'), ''), NULLIF(BTRIM(fact.payload->>'name'), ''), '') AS repo_id,
           fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest ON latest.scope_id = fact.scope_id AND latest.generation_id = fact.generation_id
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
    WHERE fact.fact_kind = 'repository'
      AND (scope.scope_kind NOT IN (` + legacy11986ExcludedKindsSQL + `) OR scope.scope_kind IS NULL)
) AS fact
WHERE repo_id <> ''
ORDER BY repo_id, observed_at DESC, fact_id DESC`

func open11986IsolatedSchema(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	return postgresproof.OpenIsolatedSchema(t, dsn, "p11986", func(ctx context.Context, db *sql.DB) error {
		for _, name := range []string{
			"ingestion_scopes", "scope_generations", "fact_records", "repository_retirements",
			"deferred_backfill_partition_memo", "argocd_manifest_scope_index",
			"fact_records_keyset_index", "fact_records_anchor_payload_trgm_idx",
		} {
			if err := execBaselineForTest(ctx, db); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE ingestion_scopes ALTER COLUMN scope_kind DROP NOT NULL`); err != nil {
			return fmt.Errorf("allow nullable scope_kind for differential test: %w", err)
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS domain_family TEXT`); err != nil {
			return fmt.Errorf("add domain_family column for differential test: %w", err)
		}
		return nil
	})
}

func seed11986SkewedCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	// 2,000 vulnerability_intelligence scopes with 2 generations each (4,000 rows)
	// and 10,000 vulnerability.cve facts so fact_records reflects real corpus skew.
	exec("vuln scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'vulnerability_intelligence:cve-' || g, 'vulnerability_intelligence', 'vulnerability_intelligence', 'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'gen-vuln-' || g || '-v2'
FROM generate_series(1, 2000) g`, at)
	exec("vuln gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-vuln-' || g || '-v' || v, 'vulnerability_intelligence:cve-' || g, 'snapshot',
       $1::timestamptz + ((v - 2) || ' hours')::interval, $1::timestamptz + ((v - 2) || ' hours')::interval,
       CASE WHEN v = 2 THEN 'active' ELSE 'superseded' END
FROM generate_series(1, 2000) g, generate_series(1, 2) v`, at)
	exec("vuln facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'vuln-' || g || '-' || k, 'vulnerability_intelligence:cve-' || g, 'gen-vuln-' || g || '-v2', 'vulnerability.cve', fact_domain_family('vulnerability.cve'),
       'sk-v-' || g || '-' || k, 'vulnerability_intelligence', 'sfk-v-' || g || '-' || k, $1, $1,
       jsonb_build_object('cve_id', 'CVE-2026-' || g, 'summary', repeat('v', 400))
FROM generate_series(1, 2000) g, generate_series(1, 5) k`, at)

	// 100 prefixed git repository scopes with 2 generations, 1 repository fact,
	// 20 content/file facts (4 .yaml + 16 .go), and 30 content_entity facts.
	exec("repo scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'repository', 'git', 'repo-' || LPAD(g::text, 4, '0'), 'git', 'p0', $1, $1, 'active', 'gen-repo-' || g || '-v2'
FROM generate_series(1, 100) g`, at)
	exec("repo gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-repo-' || g || '-v' || v, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'snapshot',
       $1::timestamptz + ((v - 2) || ' hours')::interval, $1::timestamptz + ((v - 2) || ' hours')::interval,
       CASE WHEN v = 2 THEN 'active' ELSE 'superseded' END
FROM generate_series(1, 100) g, generate_series(1, 2) v`, at)
	exec("repo facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-fact-' || g || '-v' || v, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v' || v, 'repository', fact_domain_family('repository'),
       'repo-' || g, 'git', 'repo-' || g, $1::timestamptz + ((v - 2) || ' hours')::interval, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'name', 'svc-' || g)
FROM generate_series(1, 100) g, generate_series(1, 2) v`, at)
	exec("repo cf facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-cf-' || g || '-v' || v || '-' || LPAD(k::text, 2, '0'),
       'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v' || v,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END, fact_domain_family(CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END),
       'cf-' || g || '-' || k, 'git', 'cf-' || g || '-' || k,
       $1::timestamptz + ((g * 100 + k) || ' milliseconds')::interval, $1,
       jsonb_build_object(
           'repo_id', 'repo-' || LPAD(g::text, 4, '0'),
           'content_path', CASE WHEN k <= 4 THEN 'apps/svc-' || k || '/config.yaml' ELSE 'src/file-' || k || '.go' END,
           'content_body', CASE WHEN g = 1 AND k = 5 THEN 'uses lateral-anchor-service' ELSE repeat('x', 600) END
       )
FROM generate_series(1, 100) g, generate_series(1, 2) v, generate_series(1, 20) k`, at)
	exec("repo entity facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-ent-' || g || '-' || k, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v2',
       'content_entity', fact_domain_family('content_entity'), 'ent-' || g || '-' || k, 'git', 'ent-' || g || '-' || k, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'entity_name', 'Fn' || k)
FROM generate_series(1, 100) g, generate_series(1, 30) k`, at)

	// Edge-case scopes: NULL active_generation_id fallback (prefixed + non-prefixed),
	// pinned-older active_generation_id, empty/NULL scope_kind, non-prefixed custom repo,
	// cloud account scope, repository_ref scope, and generation-less scope.
	exec("edge scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('git-repository-scope:repo-null-active', 'repository', 'git', 'repo-null-active', 'git', 'p0', $1, $1, 'active', NULL),
       ('git:null-active-custom', 'repository', 'git', 'null-active-custom', 'git', 'p0', $1, $1, 'active', NULL),
       ('git-repository-scope:repo-pinned-older', 'repository', 'git', 'repo-pinned-older', 'git', 'p0', $1, $1, 'active', 'gen-pinned-v1'),
       ('git:custom-config', 'repository', 'git', 'custom-config', 'git', 'p0', $1, $1, 'active', 'gen-custom-1'),
       ('synthetic:empty-kind', '', 'synthetic', 'empty-kind', 'synthetic', 'p0', $1, $1, 'active', 'gen-empty-kind'),
       ('synthetic:null-kind', NULL, 'synthetic', 'null-kind', 'synthetic', 'p0', $1, $1, 'active', 'gen-null-kind'),
       ('gcp:project:proj-1:relationship:global', 'account', 'gcp', 'proj-1', 'gcp', 'p0', $1, $1, 'active', 'gen-gcp-1'),
       ('git-repository-scope:repo-0001@release', 'repository_ref', 'git', 'repo-0001@release', 'git', 'p0', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'active', 'gen-ref-release'),
       ('git-repository-scope:repo-no-gens', 'repository', 'git', 'repo-no-gens', 'git', 'p0', $1, $1, 'active', NULL)`, at)
	exec("edge gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-na-v1', 'git-repository-scope:repo-null-active', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded'),
       ('gen-na-v2', 'git-repository-scope:repo-null-active', 'snapshot', $1, $1, 'pending'),
       ('gen-nac-v1', 'git:null-active-custom', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'superseded'),
       ('gen-nac-v2', 'git:null-active-custom', 'snapshot', $1, $1, 'pending'),
       ('gen-pinned-v1', 'git-repository-scope:repo-pinned-older', 'snapshot', $1::timestamptz - interval '1 hour', $1::timestamptz - interval '1 hour', 'active'),
       ('gen-pinned-v2', 'git-repository-scope:repo-pinned-older', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'pending'),
       ('gen-custom-1', 'git:custom-config', 'snapshot', $1, $1, 'active'),
       ('gen-empty-kind', 'synthetic:empty-kind', 'snapshot', $1, $1, 'active'),
       ('gen-null-kind', 'synthetic:null-kind', 'snapshot', $1, $1, 'active'),
       ('gen-gcp-1', 'gcp:project:proj-1:relationship:global', 'snapshot', $1, $1, 'active'),
       ('gen-ref-release', 'git-repository-scope:repo-0001@release', 'snapshot', $1::timestamptz + interval '1 hour', $1::timestamptz + interval '1 hour', 'active')`, at)
	exec("edge facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-na-v1', 'git-repository-scope:repo-null-active', 'gen-na-v1', 'repository', 'code', 'r-na', 'git', 'r-na', $1::timestamptz - interval '1 hour', $1, '{"repo_id":"repo-null-active"}'::jsonb),
       ('f-na-v2', 'git-repository-scope:repo-null-active', 'gen-na-v2', 'repository', 'code', 'r-na', 'git', 'r-na', $1, $1, '{"repo_id":"repo-null-active"}'::jsonb),
       ('f-na-cfg', 'git-repository-scope:repo-null-active', 'gen-na-v2', 'content', 'code', 'c-na', 'git', 'c-na', $1, $1, '{"repo_id":"repo-null-active","content_path":"cfg.yaml","content_body":"uses lateral-anchor-service"}'::jsonb),
       ('f-nac-v2', 'git:null-active-custom', 'gen-nac-v2', 'repository', 'code', 'r-nac', 'git', 'r-nac', $1, $1, '{"repo_id":"repo-null-active-custom"}'::jsonb),
       ('f-nac-cfg', 'git:null-active-custom', 'gen-nac-v2', 'content', 'code', 'c-nac', 'git', 'c-nac', $1, $1, '{"repo_id":"repo-null-active-custom","content_path":"cfg.yaml"}'::jsonb),
       ('f-pin-v1', 'git-repository-scope:repo-pinned-older', 'gen-pinned-v1', 'repository', 'code', 'r-pin', 'git', 'r-pin', $1::timestamptz - interval '1 hour', $1, '{"repo_id":"repo-pinned-older"}'::jsonb),
       ('f-pin-v2', 'git-repository-scope:repo-pinned-older', 'gen-pinned-v2', 'repository', 'code', 'r-pin', 'git', 'r-pin', $1::timestamptz + interval '1 hour', $1, '{"repo_id":"repo-pinned-older"}'::jsonb),
       ('f-pin-cfg', 'git-repository-scope:repo-pinned-older', 'gen-pinned-v1', 'content', 'code', 'c-pin', 'git', 'c-pin', $1, $1, '{"repo_id":"repo-pinned-older","content_path":"pin.yaml"}'::jsonb),
       ('f-cust-r', 'git:custom-config', 'gen-custom-1', 'repository', 'code', 'r-cu', 'git', 'r-cu', $1, $1, '{"graph_id":"repo-custom-config"}'::jsonb),
       ('f-cust-c', 'git:custom-config', 'gen-custom-1', 'content', 'code', 'c-cu', 'git', 'c-cu', $1, $1, '{"repo_id":"repo-custom-config","content_path":"c.yaml"}'::jsonb),
       ('f-ek-r', 'synthetic:empty-kind', 'gen-empty-kind', 'repository', 'code', 'r-ek', 'synthetic', 'r-ek', $1, $1, '{"repo_id":"repo-empty-kind"}'::jsonb),
       ('f-ek-c', 'synthetic:empty-kind', 'gen-empty-kind', 'content', 'code', 'c-ek', 'synthetic', 'c-ek', $1, $1, '{"repo_id":"repo-empty-kind","content_path":"e.yaml"}'::jsonb),
       ('f-nk-r', 'synthetic:null-kind', 'gen-null-kind', 'repository', 'code', 'r-nk', 'synthetic', 'r-nk', $1, $1, '{"repo_id":"repo-null-kind"}'::jsonb),
       ('f-nk-c', 'synthetic:null-kind', 'gen-null-kind', 'content', 'code', 'c-nk', 'synthetic', 'c-nk', $1, $1, '{"repo_id":"repo-null-kind","content_path":"n.yaml"}'::jsonb),
       ('f-gcp-1', 'gcp:project:proj-1:relationship:global', 'gen-gcp-1', 'gcp_cloud_relationship', 'cloud_infra', 'g-1', 'gcp', 'g-1', $1, $1, '{"target":"lateral-anchor-service"}'::jsonb),
       ('f-ref-r', 'git-repository-scope:repo-0001@release', 'gen-ref-release', 'repository', 'code', 'r-ref', 'git', 'r-ref', $1::timestamptz + interval '1 hour', $1, '{"repo_id":"repo-0001"}'::jsonb),
       ('f-ref-c', 'git-repository-scope:repo-0001@release', 'gen-ref-release', 'content', 'code', 'c-ref', 'git', 'c-ref', $1::timestamptz + interval '1 hour', $1, '{"repo_id":"repo-0001","content_path":"ref.yaml"}'::jsonb)`, at)

	// Memo rows for targeted.CatalogBaselineQuery (active + active_generation_id IS NULL fallback).
	exec("memo rows", `
INSERT INTO deferred_backfill_partition_memo (scope_id, generation_id, catalog_fingerprint, committed_at)
VALUES ('git-repository-scope:repo-0001', 'gen-repo-1-v2', 'fp-current', $1),
       ('git-repository-scope:repo-null-active', 'gen-na-v2', 'fp-current', $1),
       ('git-repository-scope:repo-0002', 'gen-repo-2-v1', 'fp-stale-superseded', $1::timestamptz - interval '1 hour')`, at)

	exec("analyze", `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records; ANALYZE deferred_backfill_partition_memo;`)
}

func assert11986ExceptAllZero(t *testing.T, ctx context.Context, db *sql.DB, label, leftQuery, rightQuery string, args ...any) {
	t.Helper()
	left := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(leftQuery), ";"))
	right := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rightQuery), ";"))
	var leftOnly, rightOnly int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+left+") EXCEPT ALL ("+right+")) AS d", args...).Scan(&leftOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (left-right): %v", label, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM (("+right+") EXCEPT ALL ("+left+")) AS d", args...).Scan(&rightOnly); err != nil {
		t.Fatalf("%s EXCEPT ALL (right-left): %v", label, err)
	}
	if leftOnly != 0 || rightOnly != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: left_only=%d right_only=%d (want 0/0)", label, leftOnly, rightOnly)
	}
}

func explain11986Prepared(t *testing.T, ctx context.Context, conn *sql.Conn, query, planMode, execArgsSQL string) string {
	t.Helper()
	const stmtName = "stmt_11986_plan_proof"
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("prepare (%s): %v", planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin (%s): %v", planMode, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	execSQL := "EXPLAIN (ANALYZE, BUFFERS) EXECUTE " + stmtName
	if execArgsSQL != "" {
		execSQL += "(" + execArgsSQL + ")"
	}
	rows, err := tx.QueryContext(ctx, execSQL)
	if err != nil {
		t.Fatalf("explain execute (%s): %v", planMode, err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		b.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return b.String()
}

func check11986LateralIndexPlan(plan string) error {
	if strings.Contains(plan, "Seq Scan on scope_generations") {
		return fmt.Errorf("plan Seq Scans scope_generations instead of using LATERAL index lookup")
	}
	lines := strings.Split(plan, "\n")
	var found bool
	for i, line := range lines {
		if !strings.Contains(line, "scope_generations_scope_latest_lookup_idx") {
			continue
		}
		found = true
		var scoped bool
		for _, next := range lines[i+1:] {
			trimmed := strings.TrimSpace(next)
			if trimmed == "" || strings.HasPrefix(trimmed, "->") {
				break
			}
			if strings.Contains(trimmed, "Index Cond:") && strings.Contains(trimmed, "scope_id =") {
				scoped = true
				break
			}
		}
		if !scoped {
			return fmt.Errorf("scope_generations_scope_latest_lookup_idx scan missing Index Cond referencing scope_id =")
		}
	}
	if !found {
		return fmt.Errorf("plan missing scope_generations_scope_latest_lookup_idx")
	}
	return nil
}

func check11986ArgoCDPlan(plan string) error {
	if err := check11986LateralIndexPlan(plan); err != nil {
		return err
	}
	if strings.Contains(plan, "Seq Scan on fact_records") {
		return fmt.Errorf("plan Seq Scans fact_records")
	}
	// On the partitioned catalog the planner may serve the pruned
	// single-partition scan from the code leaf's own
	// scope/generation index instead of the parent partitioned index;
	// either index-driven shape satisfies the guard (fact_kind then
	// rides in Filter rather than Index Cond on the leaf index).
	hasParent := strings.Contains(plan, "fact_records_scope_generation_idx")
	hasCodeLeaf := strings.Contains(plan, "fact_records_code_scope_id_generation_id")
	if !hasParent && !hasCodeLeaf {
		return fmt.Errorf("plan missing fact_records_scope_generation_idx")
	}
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "Index Cond:") &&
			strings.Contains(line, "scope_id") &&
			strings.Contains(line, "generation_id") &&
			(strings.Contains(line, "fact_kind") || hasCodeLeaf) {
			return nil
		}
	}
	return fmt.Errorf("fact_records scope/generation index missing (scope_id, generation_id) in Index Cond")
}

// check11986AnchorPlan pins the post-532 anchor shape: migrations
// 532i-532k retired fact_records_anchor_payload_trgm_idx, so the
// oversized-anchor differential query legitimately payload-filters
// (seqscan) while latest-generation resolution stays on the
// scope_generations lateral index. The guard therefore asserts only
// the lateral-index half, not a GIN bitmap scan.
func check11986AnchorPlan(plan string) error {
	return check11986LateralIndexPlan(plan)
}

func TestScopedLatestGenerationLateralLiveProof(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping #11986 live PostgreSQL proof")
	}

	db := open11986IsolatedSchema(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	seed11986SkewedCorpus(t, ctx, db)
	_, _ = db.ExecContext(ctx, `INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config) SELECT g.scope_id, g.generation_id, FALSE, EXISTS (SELECT 1 FROM fact_records f WHERE f.scope_id = g.scope_id AND f.generation_id = g.generation_id AND f.fact_kind IN ('content', 'file') AND (lower(COALESCE(f.payload->>'content_path', f.payload->>'relative_path', '')) LIKE '%.yaml' OR lower(COALESCE(f.payload->>'content_path', f.payload->>'relative_path', '')) LIKE '%.yml' OR lower(COALESCE(f.payload->>'content_path', f.payload->>'relative_path', '')) LIKE '%.json')) FROM scope_generations g ON CONFLICT (scope_id, generation_id) DO NOTHING; ANALYZE argocd_manifest_scope_index;`)

	// 1. Symmetric 0/0 EXCEPT ALL differentials across all 7 rewritten queries.
	targetRepos := []string{
		"repo-0001", "repo-0002", "repo-null-active", "repo-null-active-custom",
		"repo-pinned-older", "repo-custom-config", "repo-empty-kind", "repo-null-kind",
	}
	assert11986ExceptAllZero(t, ctx, db, "ArgoCDFirstPage",
		"SELECT fact_id, scope_id, generation_id, fact_kind FROM ("+backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery+") AS q",
		legacy11986ArgoCDFirstPageQuery, array.StringArray(targetRepos), 5000)

	assert11986ExceptAllZero(t, ctx, db, "RepoScopeResolver",
		freshness.ResolveRepoActiveGenerationsQuery, legacy11986RepoScopeResolverQuery, array.StringArray(targetRepos))
	resolved, err := freshness.RepoScopeResolver{DB: SQLDB{DB: db}}.ResolveRepoActiveGenerations(ctx, targetRepos)
	if err != nil {
		t.Fatalf("RepoScopeResolver.ResolveRepoActiveGenerations: %v", err)
	}
	if len(resolved) != len(targetRepos) {
		t.Fatalf("RepoScopeResolver resolved %d repos, want %d (%v)", len(resolved), len(targetRepos), resolved)
	}
	if got := resolved["repo-0001"]; got.ScopeID != "git-repository-scope:repo-0001" || got.GenerationID != "gen-repo-1-v2" {
		t.Fatalf("repo-0001 resolved to %+v, want canonical scope/gen", got)
	}
	if got := resolved["repo-null-active"]; got.GenerationID != "gen-na-v2" {
		t.Fatalf("repo-null-active fallback = %+v, want gen-na-v2", got)
	}
	if got := resolved["repo-pinned-older"]; got.GenerationID != "gen-pinned-v1" {
		t.Fatalf("repo-pinned-older = %+v, want active pointer gen-pinned-v1", got)
	}

	for _, repoID := range targetRepos {
		assert11986ExceptAllZero(t, ctx, db, "RepositoryFreshnessResolve/"+repoID,
			freshness.RepositoryResolveQuery, legacy11986RepoFreshnessResolveQuery, repoID)
	}

	assert11986ExceptAllZero(t, ctx, db, "AnchorFirstPage",
		"SELECT fact_id, scope_id, generation_id, fact_kind FROM ("+backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery+") AS q",
		legacy11986AnchorFirstPageQuery, array.StringArray([]string{"%lateral-anchor-service%"}), 5000)

	assert11986ExceptAllZero(t, ctx, db, "ActiveScopeGenerationPartitions",
		backfill.ActiveScopeGenerationPartitionsQuery, legacy11986ActivePartitionsQuery)

	assert11986ExceptAllZero(t, ctx, db, "ActiveRepositoryGenerations",
		backfill.ActiveRepositoryGenerationsQuery, legacy11986ActiveRepoGensQuery)

	// CatalogBaselineQuery: stale=false, stale=true, active_generation_id IS NULL, and empty memo.
	for _, tc := range []struct {
		name string
		fp   string
		owed []string
	}{
		{"current_active", "fp-current", []string{"git-repository-scope:repo-0001"}},
		{"stale_active", "fp-different", []string{"git-repository-scope:repo-0001"}},
		{"null_active_fallback", "fp-current", []string{"git-repository-scope:repo-null-active"}},
		{"owed_superseded_stale", "fp-current", []string{"git-repository-scope:repo-0002"}},
	} {
		assert11986ExceptAllZero(t, ctx, db, "CatalogBaseline/"+tc.name,
			targeted.CatalogBaselineQuery, legacy11986CatalogBaselineQuery, tc.fp, array.StringArray(tc.owed))
	}
	txEmpty, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin empty memo tx: %v", err)
	}
	if _, err := txEmpty.ExecContext(ctx, `DELETE FROM deferred_backfill_partition_memo`); err != nil {
		_ = txEmpty.Rollback()
		t.Fatalf("clear memo rows: %v", err)
	}
	var gotBase, gotStale, legBase, legStale bool
	if err := txEmpty.QueryRowContext(ctx, targeted.CatalogBaselineQuery, "fp-current", array.StringArray([]string{"git-repository-scope:repo-0001"})).Scan(&gotBase, &gotStale); err != nil {
		_ = txEmpty.Rollback()
		t.Fatalf("empty memo new query: %v", err)
	}
	if err := txEmpty.QueryRowContext(ctx, legacy11986CatalogBaselineQuery, "fp-current", array.StringArray([]string{"git-repository-scope:repo-0001"})).Scan(&legBase, &legStale); err != nil {
		_ = txEmpty.Rollback()
		t.Fatalf("empty memo legacy query: %v", err)
	}
	_ = txEmpty.Rollback()
	if gotBase != legBase || gotStale != legStale || gotBase || gotStale {
		t.Fatalf("empty memo mismatch: got=(%v,%v) legacy=(%v,%v) want=(false,false)", gotBase, gotStale, legBase, legStale)
	}

	// 2. EXPLAIN (ANALYZE, BUFFERS) plan guards under BOTH force_custom_plan and force_generic_plan.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	const (
		argoReposSQL  = "ARRAY['repo-0001','repo-0002','repo-custom-config']::text[]"
		anchorLikeSQL = "ARRAY['%lateral-anchor-service%']::text[]"
		cursorTimeSQL = "'2026-12-01T00:00:00Z'::timestamptz, 'a'::text"
	)
	planChecks := []struct {
		name  string
		query string
		args  string
		check func(string) error
	}{
		{"ArgoCDFirstPage", backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery, argoReposSQL + ", 5000", check11986ArgoCDPlan},
		{"ArgoCDCursorPage", backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery, argoReposSQL + ", " + cursorTimeSQL + ", 5000", check11986ArgoCDPlan},
		{"AnchorFirstPage", backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, anchorLikeSQL + ", 5000", check11986AnchorPlan},
		{"AnchorCursorPage", backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery, anchorLikeSQL + ", " + cursorTimeSQL + ", 5000", check11986AnchorPlan},
		{"RepoScopeResolver", freshness.ResolveRepoActiveGenerationsQuery, argoReposSQL, check11986LateralIndexPlan},
		{"RepositoryFreshnessResolve", freshness.RepositoryResolveQuery, "'repo-0001'::text", check11986LateralIndexPlan},
		{"ActiveScopeGenerationPartitions", backfill.ActiveScopeGenerationPartitionsQuery, "", check11986LateralIndexPlan},
		{"CatalogBaseline", targeted.CatalogBaselineQuery, "'fp-current'::text, ARRAY['git-repository-scope:repo-0001']::text[]", check11986LateralIndexPlan},
		{"ActiveRepositoryGenerations", backfill.ActiveRepositoryGenerationsQuery, "", check11986LateralIndexPlan},
	}
	for _, pc := range planChecks {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			plan := explain11986Prepared(t, ctx, conn, pc.query, mode, pc.args)
			t.Logf("%s (%s):\n%s", pc.name, mode, plan)
			if err := pc.check(plan); err != nil {
				t.Fatalf("%s (%s) failed plan guard: %v\n%s", pc.name, mode, err, plan)
			}
		}
	}
}
