// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// repoArmExpectedManifestFacts is the package.consumption count the
// repository-arm corpus seeds for each anchor: active-generation,
// non-tombstoned dependency variables of both payload shapes, summed over
// every scope whose source_key is the repository (repository plus
// repository_ref scopes).
var repoArmExpectedManifestFacts = map[string]int{
	// t-gen-active: 4 entity_metadata shape + 2 legacy top-level shape +
	// 550 bulk entity_metadata rows; ref scope: 4 + 2.
	repoArmTargetRepoID: 4 + 2 + 550 + 4 + 2,
	// ref-only repository: one repository_ref scope, 4 + 2.
	repoArmRefOnlyRepoID: 4 + 2,
	repoArmUnknownRepoID: 0,
}

// repoArmExpectedGapFacts is the dependency_source unsupported-target count:
// the five gap kinds in each active scope the repository owns.
var repoArmExpectedGapFacts = map[string]int{
	repoArmTargetRepoID:  5 + 5,
	repoArmRefOnlyRepoID: 5,
	repoArmUnknownRepoID: 0,
}

// seedRepoArmScopeCorpus seeds the #7088 repository-arm corpus:
//
//   - repoArmNoiseScopes repository scopes, each with 300 non-matching
//     content_entity rows and one dependency variable of each shape (the
//     entity_metadata shape, the legacy top-level config_kind shape, and a
//     vcs_dependency gap row), so an unanchored arm probes every scope;
//   - the target repository's repository scope with 16 superseded
//     generations of 550 dependency variables each, plus an active
//     generation with 20,000 non-matching rows, the matching rows of every
//     shape and gap kind, and a tombstoned copy of each matching row;
//   - a repository_ref scope for the target repository (same source_key)
//     carrying its own matching rows, which must be counted;
//   - a second repository that owns only a repository_ref scope.
func seedRepoArmScopeCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	statements := []string{
		`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT 'git-repository-scope:repository:r_noise_' || n, 'repository', 'git', 'repository:r_noise_' || n, 'git', 'repository:r_noise_' || n,
       now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, ` + strconv.Itoa(repoArmNoiseScopes) + `) AS n`, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES
('git-repository-scope:` + repoArmTargetRepoID + `', 'repository', 'git', '` + repoArmTargetRepoID + `', 'git', '` + repoArmTargetRepoID + `', now(), now(), 'active', '{}'::jsonb),
('git-repository-scope:` + repoArmTargetRepoID + `@release', 'repository_ref', 'git', '` + repoArmTargetRepoID + `', 'git', '` + repoArmTargetRepoID + `@release', now(), now(), 'active', '{}'::jsonb),
('git-repository-scope:` + repoArmRefOnlyRepoID + `@main', 'repository_ref', 'git', '` + repoArmRefOnlyRepoID + `', 'git', '` + repoArmRefOnlyRepoID + `@main', now(), now(), 'active', '{}'::jsonb)`, `
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
SELECT scope_id, 'gen-active:' || scope_id, 'sync', now(), now(), 'active' FROM ingestion_scopes
WHERE scope_id LIKE 'git-repository-scope:%'`, `
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'git-repository-scope:` + repoArmTargetRepoID + `', 'gen-old-' || g, 'sync', now(), now(), 'superseded'
FROM generate_series(1, 16) AS g`, `
UPDATE ingestion_scopes SET active_generation_id = 'gen-active:' || scope_id
WHERE scope_id LIKE 'git-repository-scope:%'`, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'noise-fill-' || n || '-' || p, scope.scope_id, scope.active_generation_id, 'content_entity', 'noise-fill-' || n || '-' || p, 'git',
       'noise-fill-' || n || '-' || p, now(), now(), FALSE,
       jsonb_build_object('repo_id', scope.source_key, 'entity_type', CASE WHEN p % 3 = 0 THEN 'Variable' ELSE 'Function' END,
                          'entity_name', 'x' || p, 'entity_metadata', jsonb_build_object('config_kind', 'env')), fact_domain_family('content_entity')
FROM generate_series(1, ` + strconv.Itoa(repoArmNoiseScopes) + `) AS n
JOIN ingestion_scopes AS scope ON scope.scope_id = 'git-repository-scope:repository:r_noise_' || n,
     generate_series(1, 300) AS p`, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'target-fill-' || p, scope_id, active_generation_id, 'content_entity', 'target-fill-' || p, 'git', 'target-fill-' || p, now(), now(), FALSE,
       jsonb_build_object('repo_id', source_key, 'entity_type', CASE WHEN p % 3 = 0 THEN 'Variable' ELSE 'Function' END,
                          'entity_name', 'x' || p, 'entity_metadata', jsonb_build_object('config_kind', 'env')), fact_domain_family('content_entity')
FROM ingestion_scopes, generate_series(1, 20000) AS p
WHERE scope_id = 'git-repository-scope:` + repoArmTargetRepoID + `'`, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'target-bulk-' || generation.generation_id || '-' || p, generation.scope_id, generation.generation_id, 'content_entity',
       'target-bulk-' || generation.generation_id || '-' || p, 'git', 'target-bulk-' || generation.generation_id || '-' || p, now(), now(), FALSE,
       jsonb_build_object('repo_id', '` + repoArmTargetRepoID + `', 'entity_type', 'Variable', 'entity_name', 'BULK_' || p,
                          'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', 'npm')),
       fact_domain_family('content_entity')
FROM scope_generations AS generation, generate_series(1, 550) AS p
WHERE generation.scope_id = 'git-repository-scope:` + repoArmTargetRepoID + `'`,
		// Matching rows of every shape in every active scope (noise scopes get
		// one of each of the first three shapes below via k <= 3 filtering),
		// each with a tombstoned twin that must never count. Shapes:
		// k 1-4 entity_metadata dependency (k=4 an unsupported ecosystem),
		// k 5-6 legacy top-level config_kind (k=5 with an unsupported
		// lockfile feature), k 7-11 the five gap kinds.
		`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'dep-' || scope.scope_id || '-' || k || '-' || tomb, scope.scope_id, scope.active_generation_id, 'content_entity',
       'dep-' || scope.scope_id || '-' || k || '-' || tomb, 'git', 'dep-' || scope.scope_id || '-' || k || '-' || tomb,
       timestamptz '2026-10-01 00:00:00+00' + k * interval '1 minute', now(), tomb = 1,
       CASE
         WHEN k <= 4 THEN jsonb_build_object('repo_id', scope.source_key, 'entity_type', 'Variable', 'entity_name', 'DEP_' || k,
              'entity_metadata', jsonb_build_object('config_kind', 'dependency', 'package_manager', CASE WHEN k = 4 THEN 'conan' ELSE 'npm' END))
         WHEN k <= 6 THEN jsonb_build_object('repo_id', scope.source_key, 'entity_type', 'Variable', 'entity_name', 'LEGACY_' || k,
              'config_kind', 'dependency',
              'entity_metadata', jsonb_build_object('package_manager', CASE WHEN k = 6 THEN 'bazel' ELSE 'npm' END,
                                                    'package_manager_flavor', 'yarn-berry',
                                                    'lockfile_unsupported_feature', CASE WHEN k = 5 THEN 'patch' END))
         ELSE jsonb_build_object('repo_id', scope.source_key, 'entity_type', 'Variable', 'entity_name', 'GAP_' || k,
              'entity_metadata', jsonb_build_object('config_kind',
                  (ARRAY['vcs_dependency', 'path_dependency', 'url_dependency', 'editable_dependency', 'unsupported_dependency'])[k - 6],
                  'package_manager', 'npm'))
       END, fact_domain_family('content_entity')
FROM ingestion_scopes AS scope, generate_series(1, 11) AS k, generate_series(0, 1) AS tomb
WHERE scope.scope_id LIKE 'git-repository-scope:%'
  AND (scope.source_key NOT LIKE 'repository:r_noise_%' OR k IN (1, 5, 7))`,
		`ANALYZE fact_records`, `ANALYZE ingestion_scopes`, `ANALYZE scope_generations`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed repository-arm corpus: %v\n%s", err, statement)
		}
	}
}

const (
	advIndexArmNoiseScopes     = 600
	advIndexArmTargetCVE       = "CVE-2026-12192"
	advIndexArmTargetPkgA      = "pkg:npm/target-pkg-a@1.0.0"
	advIndexArmTargetPkgB      = "pkg:pypi/target-pkg-b@2.0.0"
	advIndexArmTargetRepo      = "repository:r_adv_12192"
	advIndexArmTargetDigest    = "sha256:1219212192121921219212192121921219212192121921219212192121921219"
	advIndexArmTargetImageRef  = "registry.example.invalid/app:12192"
	advIndexArmCVEIdx          = "fact_records_vulnerability_active_cve_lookup_v2_idx"
	advIndexArmPkgV2Idx        = "fact_records_vulnerability_active_package_lookup_v2_idx"
	advIndexArmAffectedPkgIdx  = "fact_records_vulnerability_affected_package_lookup_idx"
	previousAdvisoryActiveCTEs = `WITH advisory_active AS (
    SELECT fact.payload, fact.observed_at FROM fact_records AS fact
    JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = ANY($1::text[]) AND fact.is_tombstone = FALSE AND generation.status = 'active'
),
sbom_document_active AS (`
	previousVulnerabilityAdvCTE = `vulnerability_advisory AS (
    SELECT 'vulnerability.advisory' AS family, COUNT(*)::int AS fact_count, MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete, NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json, NULL::text AS source_states_json, NULL::text AS unsupported_targets_json
    FROM advisory_active
    WHERE (($9 <> '' AND payload->>'cve_id' = $9)
           OR (($10 <> '' OR $11 <> '' OR $14 <> '' OR EXISTS (SELECT 1 FROM target_image_digests))
               AND payload->>'package_id' IN (SELECT package_id FROM target_advisory_packages))
           OR ($9 = '' AND $10 = '' AND $11 = '' AND $12 = '' AND $14 = ''))
      AND ($13 = '' OR payload->>'advisory_id' = $13 OR payload->>'ghsa_id' = $13 OR payload->>'osv_id' = $13)
),
`
)

// previousAdvisoryReadinessQuery rebuilds the pre-#12192 readiness SQL by
// splicing advisory_active and the unsplit vulnerability_advisory CTE back
// into ListReadinessQuery so differential parity cannot drift from production.
func previousAdvisoryReadinessQuery(t *testing.T) string {
	t.Helper()
	const headAnchor = "WITH sbom_document_active AS ("
	if strings.Count(ListReadinessQuery, headAnchor) != 1 {
		t.Fatalf("expected %q once in ListReadinessQuery", headAnchor)
	}
	rebuilt := strings.Replace(ListReadinessQuery, headAnchor, previousAdvisoryActiveCTEs, 1)
	const matAnchor = "target_advisory_packages AS MATERIALIZED ("
	if strings.Count(rebuilt, matAnchor) != 1 {
		t.Fatalf("expected %q once in ListReadinessQuery", matAnchor)
	}
	rebuilt = strings.Replace(rebuilt, matAnchor, "target_advisory_packages AS (", 1)
	return spliceRepoArmCTE(t, rebuilt, "vulnerability_advisory AS (", "vulnerability_exploitability AS (", previousVulnerabilityAdvCTE)
}

func advisoryOnlyStatement(t *testing.T, base string) string {
	t.Helper()
	const boundary = "\nSELECT family, fact_count, latest_observed_at"
	if strings.Count(base, boundary) != 1 {
		t.Fatalf("boundary %q found %d times, want 1", boundary, strings.Count(base, boundary))
	}
	head, _, _ := strings.Cut(base, boundary)
	if !strings.HasPrefix(base, head) || head == base {
		t.Fatal("advisory statement head is not a strict prefix of shipped query")
	}
	return head + "\nSELECT family, fact_count, latest_observed_at FROM vulnerability_advisory"
}

func seedAdvisoryIndexArmsCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	stmts := []string{
		fmt.Sprintf(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
SELECT 'adv-noise-scope-' || s, 'vulnerability', 'osv', 'adv-noise-' || s, 'vulnerability_intelligence', 'adv-noise-' || s, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, %[1]d) AS s;
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload) VALUES
  ('adv-target-scope', 'vulnerability', 'osv', 'adv-target', 'vulnerability_intelligence', 'adv-target', now(), now(), 'active', '{}'::jsonb),
  ('adv-inactive-scope', 'vulnerability', 'osv', 'adv-inactive', 'vulnerability_intelligence', 'adv-inactive', now(), now(), 'active', '{}'::jsonb),
  ('adv-corr-scope', 'repository', 'reducer', 'adv-corr', 'reducer', 'adv-corr', now(), now(), 'active', '{}'::jsonb);
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'adv-noise-scope-' || s, 'adv-noise-gen-' || s, 'sync', now(), now(), 'active' FROM generate_series(1, %[1]d) AS s;
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, observed_at, ingested_at, status) VALUES
  ('adv-target-scope', 'adv-target-gen-active', 'sync', now(), now(), 'active'),
  ('adv-target-scope', 'adv-target-gen-old', 'sync', now(), now(), 'superseded'),
  ('adv-inactive-scope', 'adv-inactive-gen', 'sync', now(), now(), 'superseded'),
  ('adv-corr-scope', 'adv-corr-gen', 'sync', now(), now(), 'active');
UPDATE ingestion_scopes SET active_generation_id = 'adv-noise-gen-' || substring(scope_id from 17) WHERE scope_id LIKE 'adv-noise-scope-%%';
UPDATE ingestion_scopes SET active_generation_id = 'adv-target-gen-active' WHERE scope_id = 'adv-target-scope';
UPDATE ingestion_scopes SET active_generation_id = 'adv-inactive-gen' WHERE scope_id = 'adv-inactive-scope';
UPDATE ingestion_scopes SET active_generation_id = 'adv-corr-gen' WHERE scope_id = 'adv-corr-scope';`, advIndexArmNoiseScopes),
		fmt.Sprintf(`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'adv-noise-fact-' || s || '-' || k, 'adv-noise-scope-' || s, 'adv-noise-gen-' || s,
       (ARRAY['vulnerability.cve','vulnerability.affected_package','vulnerability.affected_product'])[1 + (k %% 3)],
       'adv-noise-fact-' || s || '-' || k, 'osv', 'adv-noise-fact-' || s || '-' || k,
       timestamptz '2026-01-01 00:00:00+00' + (s * interval '1 second'), now(), FALSE,
       jsonb_build_object('cve_id', 'CVE-2025-' || lpad(((s * 100 + k) %% 90000)::text, 5, '0'),
                          'package_id', 'pkg:npm/noise-' || s || '-' || (k %% 10) || '@1.0.0',
                          'advisory_id', 'ADV-NOISE-' || s || '-' || k), fact_domain_family((ARRAY['vulnerability.cve','vulnerability.affected_package','vulnerability.affected_product'])[1 + (k %% 3)])
FROM generate_series(1, %d) AS s, generate_series(1, 40) AS k;
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'adv-other-fact-' || s || '-' || k, 'adv-noise-scope-' || s, 'adv-noise-gen-' || s,
       'content_entity', 'adv-other-' || s || '-' || k, 'git', 'adv-other-' || s || '-' || k,
       now(), now(), FALSE, jsonb_build_object('repo_id', 'repo-noise-' || s), fact_domain_family('content_entity')
FROM generate_series(1, %d) AS s, generate_series(1, 10) AS k;`,
			advIndexArmNoiseScopes, advIndexArmNoiseScopes),
		fmt.Sprintf(`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES
  ('adv-t1-cve-pkg', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.cve', 'adv-t1', 'osv', 'adv-t1', '2026-05-01T01:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '%[1]s', 'package_id', '%[2]s', 'advisory_id', 'ADV-12192-A'), fact_domain_family('vulnerability.cve')),
  ('adv-t2-affpkg-cve', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.affected_package', 'adv-t2', 'ghsa', 'adv-t2', '2026-05-01T02:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '%[1]s', 'package_id', '%[2]s', 'ghsa_id', 'GHSA-1219-2222-aaaa'), fact_domain_family('vulnerability.affected_package')),
  ('adv-t3-affprod-cve', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.affected_product', 'adv-t3', 'nvd', 'adv-t3', '2026-05-01T03:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '%[1]s', 'osv_id', 'OSV-2026-12192'), fact_domain_family('vulnerability.affected_product')),
  ('adv-t4-cve-other', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.cve', 'adv-t4', 'osv', 'adv-t4', '2026-05-01T04:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', 'CVE-2026-99999', 'package_id', '%[2]s', 'advisory_id', 'ADV-12192-A'), fact_domain_family('vulnerability.cve')),
  ('adv-t5-affpkg-nullcve', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.affected_package', 'adv-t5', 'ghsa', 'adv-t5', '2026-05-01T05:00:00Z', now(), FALSE,
   jsonb_build_object('package_id', '%[2]s', 'ghsa_id', 'GHSA-1219-2222-aaaa'), fact_domain_family('vulnerability.affected_package')),
  ('adv-t6-affpkg-pkgb', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.affected_package', 'adv-t6', 'osv', 'adv-t6', '2026-05-01T06:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', 'CVE-2026-88888', 'package_id', '%[3]s', 'osv_id', 'OSV-2026-12192'), fact_domain_family('vulnerability.affected_package')),
  ('adv-t7-affprod-emptycve', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.affected_product', 'adv-t7', 'osv', 'adv-t7', '2026-05-01T07:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '', 'package_id', '%[3]s'), fact_domain_family('vulnerability.affected_product')),
  ('adv-t8-tombstone', 'adv-target-scope', 'adv-target-gen-active', 'vulnerability.cve', 'adv-t8', 'osv', 'adv-t8', '2026-05-01T08:00:00Z', now(), TRUE,
   jsonb_build_object('cve_id', '%[1]s', 'package_id', '%[2]s'), fact_domain_family('vulnerability.cve')),
  ('adv-t9-superseded', 'adv-target-scope', 'adv-target-gen-old', 'vulnerability.affected_package', 'adv-t9', 'osv', 'adv-t9', '2026-05-01T09:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '%[1]s', 'package_id', '%[2]s'), fact_domain_family('vulnerability.affected_package')),
  ('adv-t10-inactive', 'adv-inactive-scope', 'adv-inactive-gen', 'vulnerability.cve', 'adv-t10', 'osv', 'adv-t10', '2026-05-01T10:00:00Z', now(), FALSE,
   jsonb_build_object('cve_id', '%[1]s', 'package_id', '%[2]s'), fact_domain_family('vulnerability.cve')),
  ('adv-corr-1', 'adv-corr-scope', 'adv-corr-gen', 'reducer_package_consumption_correlation', 'adv-corr-1', 'reducer', 'adv-corr-1', '2026-05-01T01:00:00Z', now(), FALSE,
   jsonb_build_object('repository_id', '%[4]s', 'package_id', '%[2]s', 'ecosystem', 'npm'), fact_domain_family('reducer_package_consumption_correlation'));
INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
VALUES (sha256('adv-img-set'::bytea), 'adv-corr-scope', sha256('adv-img-content'::bytea), 1);
INSERT INTO container_image_identity_supports (
  set_id, digest, support_id, image_ref, repository_id, outcome,
  identity_strength, canonical_writes, source_repository_ids, source_layers
) VALUES (
  sha256('adv-img-set'::bytea), '%[5]s', sha256('adv-img-support'::bytea), '%[6]s',
  'registry.example.invalid/app', 'exact_digest', 'digest', 1,
  ARRAY['%[4]s'], ARRAY['observed_resource']
);
UPDATE container_image_identity_scope_state
SET active_set_id = sha256('adv-img-set'::bytea), last_set_id = sha256('adv-img-set'::bytea),
    last_set_hash = sha256('adv-img-content'::bytea), source_system = 'git', collector_kind = 'git',
    source_confidence = 'inferred', source_fact_key = 'adv-img-1', observed_at = now(), ingested_at = now()
WHERE scope_id = 'adv-corr-scope';
ANALYZE fact_records;
ANALYZE ingestion_scopes;
ANALYZE scope_generations;`,
			advIndexArmTargetCVE, advIndexArmTargetPkgA, advIndexArmTargetPkgB,
			advIndexArmTargetRepo, advIndexArmTargetDigest, advIndexArmTargetImageRef),
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed advisory index arms corpus: %v", err)
		}
	}
}

func collectRelationScans(node repoArmPlanNode, rel string) []packageAnchorScan {
	var out []packageAnchorScan
	if node.RelationName == rel || (rel == "fact_records" && strings.HasPrefix(node.RelationName, "fact_records_")) {
		scan := packageAnchorScan{node: node, indexName: node.IndexName, indexCond: node.IndexCond}
		if node.NodeType == "Bitmap Heap Scan" {
			for _, bm := range packageAnchorBitmapIndexScans(node) {
				scan.indexName = bm.IndexName
				scan.indexCond = bm.IndexCond
				break
			}
		}
		out = append(out, scan)
	}
	for _, child := range node.Plans {
		out = append(out, collectRelationScans(child, rel)...)
	}
	return out
}

func assertAdvisoryCTEPlan(t *testing.T, ctx context.Context, conn *sql.Conn, label, statement string, args []any, wantIndexes []string, forceGeneric bool) {
	t.Helper()
	var rawJSON []byte
	var planText string
	if forceGeneric {
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("%s: SET plan_cache_mode: %v", label, err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()
		stmtName := "adv_plan_" + strings.NewReplacer("-", "_", "/", "_", " ", "_").Replace(label)
		if _, err := conn.ExecContext(ctx, readinessPrepareStatement(t, stmtName, statement, args)); err != nil {
			t.Fatalf("%s: PREPARE: %v", label, err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
		execSQL := repoArmExecuteStatement(t, stmtName, args)
		if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execSQL).Scan(&rawJSON); err != nil {
			t.Fatalf("%s: EXPLAIN generic: %v", label, err)
		}
		planText = explainText(t, ctx, conn, "EXPLAIN (ANALYZE, BUFFERS) "+execSQL)
	} else {
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_custom_plan"); err != nil {
			t.Fatalf("%s: SET custom plan: %v", label, err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()
		if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+statement, args...).Scan(&rawJSON); err != nil {
			t.Fatalf("%s: EXPLAIN custom: %v", label, err)
		}
		stmtName := "adv_custom_" + strings.NewReplacer("-", "_", "/", "_", " ", "_").Replace(label)
		if _, err := conn.ExecContext(ctx, readinessPrepareStatement(t, stmtName, statement, args)); err != nil {
			t.Fatalf("%s: PREPARE custom text: %v", label, err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
		planText = explainText(t, ctx, conn, "EXPLAIN (ANALYZE, BUFFERS) "+repoArmExecuteStatement(t, stmtName, args))
	}

	root := decodeRepoArmPlan(t, rawJSON)
	factScans := collectRelationScans(root, "fact_records")
	scopeScans := collectRelationScans(root, "ingestion_scopes")
	seenIdx := map[string]float64{}
	for _, s := range factScans {
		if s.node.ActualLoops == 0 {
			continue
		}
		seenIdx[s.indexName] += s.node.ActualLoops
		if s.node.NodeType == "Seq Scan" || s.indexName == "fact_records_scope_generation_idx" || s.indexName == "fact_records_scope_generation_keyset_idx" || s.indexName == "" {
			t.Errorf("%s: executed forbidden fact_records scan node=%s index=%q loops=%.0f buffers=%d",
				label, s.node.NodeType, s.indexName, s.node.ActualLoops, s.node.SharedHit+s.node.SharedRead)
		}
		if s.node.ActualLoops > 10 {
			t.Errorf("%s: fact_records scan %q ran %.0f loops, want <= 10 (fact-first, << %d scopes)",
				label, s.indexName, s.node.ActualLoops, advIndexArmNoiseScopes)
		}
	}
	for _, s := range scopeScans {
		if s.node.ActualLoops == 0 {
			continue
		}
		if s.node.NodeType == "Seq Scan" || s.node.ActualLoops >= 50 {
			t.Errorf("%s: ingestion_scopes ran scope-first node=%s index=%q loops=%.0f (want fact-first PK probes << %d scopes)",
				label, s.node.NodeType, s.indexName, s.node.ActualLoops, advIndexArmNoiseScopes)
		}
	}
	if len(wantIndexes) == 0 && len(seenIdx) > 0 {
		t.Errorf("%s: expected 0 executed fact_records scans for empty target_advisory_packages, got %v", label, seenIdx)
	}
	for _, want := range wantIndexes {
		if seenIdx[want] == 0 {
			t.Errorf("%s: expected executed index %q, saw %v", label, want, seenIdx)
		}
	}
	t.Logf("%s: generic=%t exec_ms=%.3f shared_bufs=%d fact_idx=%v\n%s",
		label, forceGeneric, executionTimeMs(t, rawJSON), root.SharedHit+root.SharedRead, seenIdx, planText)
}

func runReadinessAdvisoryIndexArmsLive(t *testing.T) {
	dsn := os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DSN")
	optIn := os.Getenv("ESHU_PACKAGE_CONSUMPTION_SCOPE_PROOF_DISPOSABLE")
	ctx, db := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 5*time.Minute)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("ApplyBootstrap(): %v", err)
	}
	seedAdvisoryIndexArmsCorpus(t, ctx, db)

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("db.Conn(): %v", err)
	}
	defer func() { _ = conn.Close() }()

	authArgs := supplyChainImpactCallerAuthorizationArgs(ctx)
	withAuth := func(base []any) []any {
		out := make([]any, 0, len(base)+len(authArgs))
		out = append(out, base...)
		return append(out, authArgs...)
	}

	planCases := []struct {
		name        string
		query       ReadinessQuery
		target      readinessTarget
		wantIndexes []string
	}{
		{name: "digest_empty", query: ReadinessQuery{SubjectDigest: advIndexArmTargetDigest}, wantIndexes: nil},
		{name: "digest_pkgs", query: ReadinessQuery{SubjectDigest: advIndexArmTargetDigest}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}}, wantIndexes: []string{advIndexArmPkgV2Idx, advIndexArmAffectedPkgIdx}},
		{name: "cve_only", query: ReadinessQuery{CVEID: advIndexArmTargetCVE}, wantIndexes: []string{advIndexArmCVEIdx}},
		{name: "cve_and_digest", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, SubjectDigest: advIndexArmTargetDigest}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}}, wantIndexes: []string{advIndexArmCVEIdx, advIndexArmPkgV2Idx, advIndexArmAffectedPkgIdx}},
	}
	legacyAdvSQL := advisoryOnlyStatement(t, ListReadinessQuery)
	currentAdvSQL := advisoryOnlyStatement(t, listCurrentReadinessQuery)
	for _, tc := range planCases {
		baseArgs := readinessArgsForTarget(tc.target, tc.query)
		currArgs := withAuth(baseArgs)
		for _, generic := range []bool{false, true} {
			mode := map[bool]string{false: "custom", true: "generic"}[generic]
			assertAdvisoryCTEPlan(t, ctx, conn, tc.name+"_legacy_"+mode, legacyAdvSQL, baseArgs, tc.wantIndexes, generic)
			assertAdvisoryCTEPlan(t, ctx, conn, tc.name+"_current_"+mode, currentAdvSQL, currArgs, tc.wantIndexes, generic)
		}
		for _, full := range []struct {
			label string
			sql   string
			args  []any
		}{
			{tc.name + "_full_legacy", ListReadinessQuery, baseArgs},
			{tc.name + "_full_current", listCurrentReadinessQuery, currArgs},
		} {
			var raw []byte
			if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+full.sql, full.args...).Scan(&raw); err != nil {
				t.Fatalf("%s full EXPLAIN: %v", full.label, err)
			}
			t.Logf("%s: exec_ms=%.3f shared_bufs=%d", full.label, executionTimeMs(t, raw), decodeRepoArmPlan(t, raw).SharedHit+decodeRepoArmPlan(t, raw).SharedRead)
		}
	}
	runReadinessImageRefAdvisoryPlanProof(t, ctx, db, conn, withAuth)

	prevLegacy := previousAdvisoryReadinessQuery(t)
	prevCurrent := currentScannerReadinessSQL(prevLegacy)
	parityCases := []struct {
		name      string
		query     ReadinessQuery
		target    readinessTarget
		kindSlice []string
		wantCount int
	}{
		{name: "cve_only", query: ReadinessQuery{CVEID: advIndexArmTargetCVE}, wantCount: 3},
		{name: "cve_only_with_target_pkgs", query: ReadinessQuery{CVEID: advIndexArmTargetCVE}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA}}, wantCount: 3},
		{name: "package_only", query: ReadinessQuery{PackageID: advIndexArmTargetPkgA}, wantCount: 4},
		{name: "repository_only", query: ReadinessQuery{RepositoryID: advIndexArmTargetRepo}, wantCount: 4},
		{name: "digest_empty_pkgs", query: ReadinessQuery{SubjectDigest: advIndexArmTargetDigest}, wantCount: 0},
		{name: "digest_populated_pkgs", query: ReadinessQuery{SubjectDigest: advIndexArmTargetDigest}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}}, wantCount: 6},
		{name: "image_ref_via_target_digests", query: ReadinessQuery{ImageRef: advIndexArmTargetImageRef}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA}}, wantCount: 4},
		{name: "image_ref_no_identity_populated_pkgs", query: ReadinessQuery{ImageRef: advIndexArmScanOnlyImageRef}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}}, wantCount: 6},
		{name: "combined_cve_and_package", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, PackageID: advIndexArmTargetPkgA}, wantCount: 5},
		{name: "combined_cve_and_digest", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, SubjectDigest: advIndexArmTargetDigest}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}}, wantCount: 7},
		{name: "advisory_id_filter", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, PackageID: advIndexArmTargetPkgA, AdvisoryID: "ADV-12192-A"}, wantCount: 2},
		{name: "ghsa_id_filter", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, PackageID: advIndexArmTargetPkgA, AdvisoryID: "GHSA-1219-2222-aaaa"}, wantCount: 2},
		{name: "osv_id_filter", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, SubjectDigest: advIndexArmTargetDigest, AdvisoryID: "OSV-2026-12192"}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgB}}, wantCount: 2},
		{name: "subset_kinds_cve", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, PackageID: advIndexArmTargetPkgA}, kindSlice: []string{"vulnerability.cve"}, wantCount: 2},
		{name: "subset_kinds_affected_package", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, PackageID: advIndexArmTargetPkgA}, kindSlice: []string{"vulnerability.affected_package"}, wantCount: 2},
		{name: "subset_kinds_affected_product", query: ReadinessQuery{CVEID: advIndexArmTargetCVE, SubjectDigest: advIndexArmTargetDigest}, target: readinessTarget{PackageIDs: []string{advIndexArmTargetPkgB}}, kindSlice: []string{"vulnerability.affected_product"}, wantCount: 2},
		{name: "all_empty_unanchored", query: ReadinessQuery{}, wantCount: advIndexArmNoiseScopes*40 + 7},
	}
	for _, tc := range parityCases {
		args := readinessArgsForTarget(tc.target, tc.query)
		if tc.kindSlice != nil {
			args[0] = array.Of(tc.kindSlice)
		}
		gotLegacy := readinessResultRows(t, ctx, db, ListReadinessQuery, args...)
		wantLegacy := readinessResultRows(t, ctx, db, prevLegacy, args...)
		if !reflect.DeepEqual(gotLegacy, wantLegacy) {
			t.Errorf("parity legacy %s mismatch\n got=%v\nwant=%v", tc.name, gotLegacy, wantLegacy)
		}
		wantPrefix := fmt.Sprintf("{vulnerability.advisory true}|{%d true}|", tc.wantCount)
		foundPin := false
		for _, row := range gotLegacy {
			if strings.HasPrefix(row, wantPrefix) {
				foundPin = true
				break
			}
		}
		if !foundPin {
			t.Errorf("parity %s: expected vulnerability.advisory count %d, rows=%v", tc.name, tc.wantCount, gotLegacy)
		}
		currArgs := withAuth(args)
		gotCurr := readinessResultRows(t, ctx, db, listCurrentReadinessQuery, currArgs...)
		wantCurr := readinessResultRows(t, ctx, db, prevCurrent, currArgs...)
		if !reflect.DeepEqual(gotCurr, wantCurr) {
			t.Errorf("parity current %s mismatch\n got=%v\nwant=%v", tc.name, gotCurr, wantCurr)
		}
	}
}
