// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Live proof for issue #11830. It runs only against the disposable PostgreSQL
// named by ESHU_BACKFILL_BOUNDS_PROOF_DSN with
// ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE=1.
package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11830 disposable PostgreSQL 18 proof that ActiveScopeGenerationPartitionsQuery drops vulnerability_intelligence and other non-relationship scope kinds while keeping repository, account, and empty-kind scopes, that ListArgoCDGeneratorConfigFactRecordsFirstPageQuery scopes fact_records reads to target config repositories via fact_records_scope_generation_idx with zero Seq Scan on fact_records (preserving both git-repository-scope: and non-prefixed repository-fact scopes), and that ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery excludes non-relationship scopes and avoids a Seq Scan on fact_records; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_BACKFILL_BOUNDS_PROOF_DISPOSABLE ESHU_BACKFILL_BOUNDS_PROOF_DSN

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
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
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'vuln-' || g || '-' || k, 'vulnerability_intelligence:cve-' || g, 'gen-vuln-' || g, 'vulnerability.cve',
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
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-fact-' || g, 'git-repository-scope:repo-' || LPAD(g::text, 4, '0'), 'gen-repo-' || g || '-v2', 'repository',
       'repo-' || g, 'git', 'repo-' || g, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'name', 'service-' || g)
FROM generate_series(1, 100) g`, at)
	exec("repo content/file facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-cf-' || g || '-v' || v || '-' || LPAD(k::text, 2, '0'),
       'git-repository-scope:repo-' || LPAD(g::text, 4, '0'),
       'gen-repo-' || g || '-v' || v,
       CASE WHEN k % 2 = 0 THEN 'content' ELSE 'file' END,
       'cf-' || g || '-' || k, 'git', 'cf-' || g || '-' || k,
       $1::timestamptz + ((g * 100 + k) || ' milliseconds')::interval, $1::timestamptz,
       jsonb_build_object(
           'repo_id', 'repo-' || LPAD(g::text, 4, '0'),
           'content_path', CASE WHEN k <= 4 THEN 'apps/svc-' || k || '/config.yaml' ELSE 'src/file-' || k || '.go' END,
           'content_body', CASE WHEN g = 1 AND k = 5 THEN 'uses payments-anchor-service' ELSE repeat('x', 800) END
       )
FROM generate_series(1, 100) g, generate_series(1, 2) v, generate_series(1, 20) k`, at)
	exec("repo content_entity facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'repo-ent-' || g || '-' || k,
       'git-repository-scope:repo-' || LPAD(g::text, 4, '0'),
       'gen-repo-' || g || '-v2',
       'content_entity', 'ent-' || g || '-' || k, 'git', 'ent-' || g || '-' || k, $1, $1,
       jsonb_build_object('repo_id', 'repo-' || LPAD(g::text, 4, '0'), 'entity_name', 'Fn' || k)
FROM generate_series(1, 100) g, generate_series(1, 30) k`, at)

	// 5 GCP account scopes with gcp_cloud_relationship facts.
	exec("gcp scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'gcp:project:proj-' || g || ':relationship:global', 'account', 'gcp', 'proj-' || g, 'gcp', 'p0', $1, $1, 'active', 'gen-gcp-' || g
FROM generate_series(1, 5) g`, at)
	exec("gcp gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-gcp-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'snapshot', $1, $1, 'active'
FROM generate_series(1, 5) g`, at)
	exec("gcp facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'gcp-rel-' || g, 'gcp:project:proj-' || g || ':relationship:global', 'gen-gcp-' || g, 'gcp_cloud_relationship',
       'gcp-' || g, 'gcp', 'gcp-' || g, $1::timestamptz + (g || ' seconds')::interval, $1::timestamptz,
       jsonb_build_object('source_full_resource_name', 'svc-' || g, 'target_full_resource_name', 'payments-anchor-service')
FROM generate_series(1, 5) g`, at)

	// 5 additional non-relationship scopes (must be excluded).
	for _, nonRel := range []struct {
		id   string
		kind scope.ScopeKind
	}{
		{"cicd:run-1", scope.KindCICDRun},
		{"k8s:cluster-1", scope.KindCluster},
		{"git-repository-scope:repo-0001@feature", scope.KindRepositoryRef},
		{"tfstate:snap-1", scope.KindStateSnapshot},
		{"docs:source-1", scope.KindDocumentationSource},
	} {
		genID := "gen-" + nonRel.id
		exec("non-rel scope "+nonRel.id, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, 'synthetic', $1, 'synthetic', 'p0', $3, $3, 'active', $4)`, nonRel.id, string(nonRel.kind), at, genID)
		exec("non-rel gen "+nonRel.id, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ($1, $2, 'snapshot', $3, $3, 'active')`, genID, nonRel.id, at)
	}

	// Non-prefixed repository scope (like synthetic test fixtures) plus an empty
	// scope_kind scope to verify the fallback arm and empty-kind safety.
	exec("custom scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('git:custom-config', 'repository', 'git', 'custom-config', 'git', 'p0', $1, $1, 'active', 'gen-custom-config'),
       ('synthetic:empty-kind', '', 'synthetic', 'empty-kind', 'synthetic', 'p0', $1, $1, 'active', 'gen-empty-kind')`, at)
	exec("custom gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-custom-config', 'git:custom-config', 'snapshot', $1, $1, 'active'),
       ('gen-empty-kind', 'synthetic:empty-kind', 'snapshot', $1, $1, 'active')`, at)
	exec("custom facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('repo-custom-fact', 'git:custom-config', 'gen-custom-config', 'repository', 'rc', 'git', 'rc', $1::timestamptz, $1::timestamptz, '{"repo_id":"repo-custom-config","name":"custom-config"}'::jsonb),
       ('cfg-custom-yaml', 'git:custom-config', 'gen-custom-config', 'content', 'cc', 'git', 'cc', $1::timestamptz + interval '10 seconds', $1::timestamptz, '{"repo_id":"repo-custom-config","content_path":"services/prod/config.yaml","content_body":"addon: payments"}'::jsonb)`, at)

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

	// 1. Partition enumeration: all 107 seeded relationship-eligible scopes
	// (100 repo + 5 GCP account + 1 custom + 1 empty-kind) must be returned
	// and all 2,005 seeded non-relationship scopes must be filtered out.
	// Bootstrap singleton anchor scopes (eshu:global, synthetic:advisory-groups)
	// are tolerated separately so unrelated migrations cannot flake this check.
	partitions, err := backfill.LoadActiveScopeGenerationPartitions(ctx, adapter)
	if err != nil {
		t.Fatalf("LoadActiveScopeGenerationPartitions: %v", err)
	}
	nonAnchorCount := 0
	seenCustom := false
	seenEmptyKind := false
	gcpCount := 0
	repoCount := 0
	for _, p := range partitions {
		if strings.HasPrefix(p.ScopeID, "vulnerability_intelligence:") ||
			strings.HasPrefix(p.ScopeID, "cicd:") ||
			strings.HasPrefix(p.ScopeID, "k8s:") ||
			strings.HasPrefix(p.ScopeID, "tfstate:") ||
			strings.HasPrefix(p.ScopeID, "docs:") ||
			strings.Contains(p.ScopeID, "@feature") {
			t.Fatalf("non-relationship partition leaked into backfill: %+v", p)
		}
		if p.ScopeID == "eshu:global" || p.ScopeID == "synthetic:advisory-groups" {
			continue
		}
		nonAnchorCount++
		switch {
		case strings.HasPrefix(p.ScopeID, scope.GitRepositoryScopePrefix):
			repoCount++
		case strings.HasPrefix(p.ScopeID, "gcp:project:"):
			gcpCount++
		case p.ScopeID == "git:custom-config":
			seenCustom = true
		case p.ScopeID == "synthetic:empty-kind":
			seenEmptyKind = true
		}
	}
	if nonAnchorCount != 107 || repoCount != 100 || gcpCount != 5 || !seenCustom || !seenEmptyKind {
		t.Fatalf("partitions mismatch: nonAnchor=%d repo=%d gcp=%d custom=%v emptyKind=%v (want 107/100/5/true/true)",
			nonAnchorCount, repoCount, gcpCount, seenCustom, seenEmptyKind)
	}
	partPlan := explainBoundsShape(t, ctx, database, backfill.ActiveScopeGenerationPartitionsQuery)
	t.Logf("ActiveScopeGenerationPartitionsQuery plan:\n%s", partPlan)

	// 2. ArgoCD config reload: parity vs legacy unscoped query + indexed plan.
	configRepos := []string{"repo-0001", "repo-0002", "repo-0003", "repo-0004", "repo-0005", "repo-custom-config"}
	wantConfigIDs := queryFactIDs(t, ctx, database, legacyUnscopedArgoCDConfigFirstPageQuery, configRepos, 5000)
	if len(wantConfigIDs) != 21 {
		t.Fatalf("legacy config query returned %d rows, want 21 (5*4 + 1 custom)", len(wantConfigIDs))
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

	legacyConfigPlan := explainBoundsShape(t, ctx, database, legacyUnscopedArgoCDConfigFirstPageQuery, configRepos, 5000)
	shippedConfigPlan := explainBoundsShape(t, ctx, database, backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery, configRepos, 5000)
	t.Logf("ArgoCD config BEFORE plan:\n%s\nArgoCD config AFTER plan:\n%s", legacyConfigPlan, shippedConfigPlan)
	if strings.Contains(shippedConfigPlan, "Seq Scan on fact_records") {
		t.Fatalf("shipped ArgoCD config plan still Seq Scans fact_records:\n%s", shippedConfigPlan)
	}
	if !strings.Contains(shippedConfigPlan, "fact_records_scope_generation") {
		t.Fatalf("shipped ArgoCD config plan did not use a fact_records_scope_generation index:\n%s", shippedConfigPlan)
	}

	// 3. Anchor-scoped load: parity vs legacy unscoped query + indexed plan.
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

	legacyAnchorPlan := explainBoundsShape(t, ctx, database, legacyUnscopedAnchorFirstPageQuery, likeTerms, 5000)
	shippedAnchorPlan := explainBoundsShape(t, ctx, database, backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery, likeTerms, 5000)
	t.Logf("Anchor-scoped BEFORE plan:\n%s\nAnchor-scoped AFTER plan:\n%s", legacyAnchorPlan, shippedAnchorPlan)
	if strings.Contains(shippedAnchorPlan, "Seq Scan on fact_records") {
		t.Fatalf("shipped anchor-scoped plan still Seq Scans fact_records:\n%s", shippedAnchorPlan)
	}
	if !strings.Contains(shippedAnchorPlan, "fact_records_scope_generation") &&
		!strings.Contains(shippedAnchorPlan, "fact_records_anchor_payload_trgm_idx") {
		t.Fatalf("shipped anchor-scoped plan did not use a fact_records index:\n%s", shippedAnchorPlan)
	}
}
