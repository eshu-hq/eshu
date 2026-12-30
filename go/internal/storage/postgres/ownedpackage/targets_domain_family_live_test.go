// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

type ownedPackagePlanMetrics struct {
	execMS           float64
	planMS           float64
	sharedBuffers    int64
	actualRows       int64
	factRelations    []string
	nonCodeRelations []string
	seqScanRelations []string
	indexScans       []string
	foldedIdxScans   int
	pkeyScans        int
	rawJSON          string
}

type ownedPackageExplainNode struct {
	NodeType        string                    `json:"Node Type"`
	Relation        string                    `json:"Relation Name"`
	IndexName       string                    `json:"Index Name"`
	ActualRows      float64                   `json:"Actual Rows"`
	ActualLoops     float64                   `json:"Actual Loops"`
	SharedHitBlocks float64                   `json:"Shared Hit Blocks"`
	SharedReadBlock float64                   `json:"Shared Read Blocks"`
	Plans           []ownedPackageExplainNode `json:"Plans"`
}

// TestOwnedPackageTargetsDomainFamilyPruningLive proves #13121 Surface 4 on
// live PostgreSQL 18:
//  1. On a post-524 8-partition LIST(domain_family) fact_records table with
//     migration 247's fact_records_active_package_dependency_folded_entity_idx
//     attached to fact_records_code, EVERY owned-package target and resolver
//     statement prunes to fact_records_code alone (1 of 8 partitions) and
//     seeks fact_records_active_package_dependency_folded_entity_idx (plus
//     fact_records_code_pkey on the delta-overlay base PK arm), with zero Seq
//     Scans on any fact_records partition and exact EXCEPT 0/0 row parity
//     against the unpruned BEFORE baseline (which touches all 8 partitions).
//  2. On a pre-524 unpartitioned schema with nullable domain_family, active
//     and delta-base dependency rows with domain_family IS NULL remain fully
//     visible through both ListOwnedPackageDependencyTargets (clock and
//     slot-progress, with and without delta overlay) and
//     ResolveOwnedPackageNames (by-name, sbt binary-artifact, PyPI, swift).
func TestOwnedPackageTargetsDomainFamilyPruningLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13121 owned-package domain_family pruning live proof")
	}

	t.Run("post_524_eight_partition_pruning_and_folded_index", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "owned_pkg_df_13121_part", setupOwnedPackage13121PartitionedSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		seedOwnedPackage13121PartitionedCorpus(t, ctx, db)
		verifyOwnedPackage13121PartitionedPlansAndParity(t, ctx, db)
	})

	t.Run("pre_524_nullable_domain_family_visibility", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "owned_pkg_df_13121_null", setupOwnedPackage13121NullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyOwnedPackage13121NullableVisibility(t, ctx, db)
	})
}

func setupOwnedPackage13121PartitionedSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			is_delta BOOLEAN NOT NULL DEFAULT FALSE, source_commit_sha TEXT NULL,
			delta_baseline_commit_sha TEXT NULL, delta_union_base_commit_sha TEXT NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE owned_target_slot_progress (
			collector_instance_id TEXT NOT NULL,
			derivation_kind TEXT NOT NULL,
			virtual_slot INT NOT NULL,
			last_planned_window_start BIGINT NOT NULL,
			last_planned_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (collector_instance_id, derivation_kind, virtual_slot)
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
	}
	for _, family := range testfixtures.FactRecordPartitions {
		ddl = append(ddl, fmt.Sprintf(
			`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	// Attach migration 247's folded entity index to fact_records_code (post-524
	// leaf-local shape) and scope_generation index on the partitioned parent.
	ddl = append(ddl,
		`CREATE INDEX fact_records_active_package_dependency_folded_entity_idx
			ON fact_records_code (
				(payload->'entity_metadata'->>'package_manager'),
				((LOWER(TRIM(payload->>'entity_name') COLLATE "C")) COLLATE "default"),
				observed_at ASC,
				fact_id ASC,
				generation_id
			)
			WHERE fact_kind = 'content_entity'
			  AND source_system = 'git'
			  AND payload->>'entity_type' = 'Variable'
			  AND payload->'entity_metadata'->>'config_kind' = 'dependency'`,
		`CREATE INDEX fact_records_scope_generation_idx
			ON fact_records (scope_id, generation_id, fact_kind)`,
	)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply partitioned DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func seedOwnedPackage13121PartitionedCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	// 250 active git scopes (each with a superseded prior generation and one
	// delta-active scope with a superseded base), ~15,000 code-partition
	// dependency rows across npm (majority), gradle/maven/sbt, pypi, and swift,
	// plus 1,500 rows in each of the 7 non-code partitions (10,500 non-code
	// rows) so unpruned scans pay real I/O across all 8 leaves.
	seed := `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind,
     partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'op-' || lpad(n::text, 3, '0'), 'repository', 'git', 'op-' || n, 'git', 'op-' || n,
       now(), now(), 'active', 'op-' || lpad(n::text, 3, '0') || '-active'
FROM generate_series(1, 250) AS n;

INSERT INTO scope_generations
    (scope_id, generation_id, trigger_kind, is_delta, source_commit_sha,
     delta_baseline_commit_sha, delta_union_base_commit_sha,
     observed_at, ingested_at, status, activated_at)
SELECT 'op-' || lpad(n::text, 3, '0'), 'op-' || lpad(n::text, 3, '0') || g.suffix,
       'sync',
       (n = 1 AND g.suffix = '-active'),
       'sha-' || n || g.suffix,
       CASE WHEN n = 1 AND g.suffix = '-active' THEN 'sha-1-old' END,
       CASE WHEN n = 1 AND g.suffix = '-active' THEN 'sha-1-old' END,
       now() - g.age, now() - g.age, g.status, now() - g.age
FROM generate_series(1, 250) AS n,
     (VALUES ('-old', 'superseded', interval '2 day'), ('-active', 'active', interval '1 day')) AS g(suffix, status, age);

INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'op-code-' || lpad(n::text, 3, '0') || g.suffix || '-' || lpad(i::text, 3, '0'),
       'op-' || lpad(n::text, 3, '0'),
       'op-' || lpad(n::text, 3, '0') || g.suffix,
       'content_entity', 'code',
       'op:code:' || n || ':' || i, 'git', 'op:code:' || n || ':' || i,
       timestamptz '2026-12-01 00:00:00+00' + ((n * 100 + i) || ' milliseconds')::interval,
       now(), (i % 41 = 0),
       jsonb_build_object(
           'repo_id', 'op-' || lpad(n::text, 3, '0'),
           'relative_path', CASE WHEN d.manager = 'swift' THEN 'Package.resolved' ELSE 'package.json' END,
           'entity_type', 'Variable',
           'entity_name', d.name,
           'entity_metadata', jsonb_strip_nulls(jsonb_build_object(
               'config_kind', 'dependency',
               'package_manager', d.manager,
               'value', '1.0.' || (i % 7),
               'lockfile', 'true',
               'source_location', d.source_loc,
               'sbt_cross_version', d.sbt_cross,
               'sbt_binary_artifact', d.sbt_artifact)))
FROM generate_series(1, 250) AS n
CROSS JOIN (VALUES ('-old', 12), ('-active', 48)) AS g(suffix, lim)
CROSS JOIN LATERAL generate_series(0, g.lim - 1) AS i
CROSS JOIN LATERAL (
    SELECT CASE
               WHEN i = 0 THEN 'gradle'
               WHEN i = 1 THEN 'maven'
               WHEN i = 2 THEN 'sbt'
               WHEN i = 3 THEN 'pypi'
               WHEN i = 4 THEN 'swift'
               ELSE 'npm'
           END AS manager,
           CASE
               WHEN i = 0 THEN 'org.example:gradle-lib-' || (n % 25)
               WHEN i = 1 THEN 'org.example:maven-lib-' || (n % 25)
               WHEN i = 2 THEN 'com.example:sbt-lib-' || (n % 20)
               WHEN i = 3 THEN 'Foo__Bar_' || (n % 20)
               WHEN i = 4 THEN 'swift-pkg-' || (n % 15)
               ELSE 'npm-pkg-' || ((n * 13 + i * 7) % 600)
           END AS name,
           CASE
               WHEN i = 4 THEN 'https://github.com/example/swift-pkg-' || (n % 15) || '.git'
               ELSE 'package.json'
           END AS source_loc,
           CASE WHEN i = 2 THEN 'binary' END AS sbt_cross,
           CASE WHEN i = 2 THEN 'com.example:sbt-lib-' || (n % 20) || '_2.13' END AS sbt_artifact
) AS d;

INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
     source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'op-nc-' || fam.family || '-' || lpad(i::text, 4, '0'),
       'op-' || lpad(((i % 250) + 1)::text, 3, '0'),
       'op-' || lpad(((i % 250) + 1)::text, 3, '0') || '-active',
       fam.kind, fam.family,
       'op:nc:' || fam.family || ':' || i, 'git', 'op:nc:' || fam.family || ':' || i,
       timestamptz '2026-12-02 00:00:00+00' + (i || ' milliseconds')::interval,
       now(), FALSE,
       jsonb_build_object('marker', fam.family, 'seq', i)
FROM (VALUES
    ('documentation', 'documentation_document'),
    ('cloud_infra', 'aws_resource'),
    ('identity_secrets', 'aws_iam_principal'),
    ('kubernetes_runtime', 'kubernetes_live.service'),
    ('supply_chain', 'vulnerability.cve'),
    ('operations', 'incident.record'),
    ('reducer_derived', 'reducer_cloud_resource_identity')
) AS fam(family, kind)
CROSS JOIN generate_series(1, 1500) AS i;
`
	if _, err := db.ExecContext(ctx, seed); err != nil {
		t.Fatalf("seed 8-partition owned-package corpus: %v", err)
	}
	for _, stmt := range []string{
		"VACUUM ANALYZE fact_records",
		"ANALYZE ingestion_scopes",
		"ANALYZE scope_generations",
		"ANALYZE owned_target_slot_progress",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, family := range testfixtures.FactRecordPartitions {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM fact_records_"+family).Scan(&count); err != nil {
			t.Fatalf("count fact_records_%s: %v", family, err)
		}
		if count == 0 {
			t.Fatalf("partition fact_records_%s is empty; every leaf must be populated", family)
		}
	}
}

func explainOwnedPackagePlan(t *testing.T, ctx context.Context, db *sql.DB, query string, args []any) ownedPackagePlanMetrics {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN query: %v\n%s", err, query)
	}
	var docs []struct {
		Plan            ownedPackageExplainNode `json:"Plan"`
		PlanningTimeMS  float64                 `json:"Planning Time"`
		ExecutionTimeMS float64                 `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode EXPLAIN JSON: %v\n%s", err, string(raw))
	}
	root := docs[0].Plan
	m := ownedPackagePlanMetrics{
		planMS:        docs[0].PlanningTimeMS,
		execMS:        docs[0].ExecutionTimeMS,
		sharedBuffers: int64(root.SharedHitBlocks + root.SharedReadBlock),
		actualRows:    int64(root.ActualRows),
		rawJSON:       string(raw),
	}
	factRelSet := map[string]struct{}{}
	nonCodeSet := map[string]struct{}{}
	seqSet := map[string]struct{}{}
	var walk func(n ownedPackageExplainNode, parentRel string)
	walk = func(n ownedPackageExplainNode, parentRel string) {
		rel := n.Relation
		if rel == "" && n.NodeType == "Bitmap Index Scan" {
			rel = parentRel
		}
		if strings.HasPrefix(n.Relation, "fact_records") {
			factRelSet[n.Relation] = struct{}{}
			if n.Relation != "fact_records_code" {
				nonCodeSet[n.Relation] = struct{}{}
			}
			if n.NodeType == "Seq Scan" {
				seqSet[n.Relation] = struct{}{}
			}
		}
		if strings.HasPrefix(rel, "fact_records") {
			if n.NodeType == "Index Scan" || n.NodeType == "Index Only Scan" || n.NodeType == "Bitmap Index Scan" {
				m.indexScans = append(m.indexScans, fmt.Sprintf("%s(%s on %s)", n.NodeType, n.IndexName, rel))
				if n.IndexName == "fact_records_active_package_dependency_folded_entity_idx" {
					m.foldedIdxScans++
				}
				if n.IndexName == "fact_records_code_pkey" {
					m.pkeyScans++
				}
			}
		}
		nextParent := parentRel
		if n.Relation != "" {
			nextParent = n.Relation
		}
		for _, child := range n.Plans {
			walk(child, nextParent)
		}
	}
	walk(root, "")
	m.factRelations = slices.Sorted(maps.Keys(factRelSet))
	m.nonCodeRelations = slices.Sorted(maps.Keys(nonCodeSet))
	m.seqScanRelations = slices.Sorted(maps.Keys(seqSet))
	return m
}

func verifyOwnedPackage13121PartitionedPlansAndParity(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	parts, err := ownedResolverPartsOnce()
	if err != nil {
		t.Fatalf("ownedResolverPartsOnce: %v", err)
	}
	baseCandidatesSQL, err := factoverlay.DeriveBaseQuery(ownedPackageBaseCandidatesActiveQuery, ownedPackageBaseCandidatesScopeParam)
	if err != nil {
		t.Fatalf("deriveDeltaOverlayBaseQuery: %v", err)
	}
	clockSQL := ListDependencyTargetsQuery(true, true)
	progressSQL := listOwnedPackageDependencySlotProgressQuery(true, true)
	overlaidClockSQL, err := deriveOwnedPackageOverlaidQuery(clockSQL, true, 5)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(clock): %v", err)
	}
	overlaidProgressSQL, err := deriveOwnedPackageOverlaidQuery(progressSQL, true, 9)
	if err != nil {
		t.Fatalf("deriveOwnedPackageOverlaidQuery(slot_progress): %v", err)
	}

	mavenManagers := ownedPackageManagerFilterValues([]string{"maven"}, true, true)
	pypiManagers := ownedPackageManagerFilterValues([]string{"pypi"}, true, false)
	swiftManagers := ownedPackageManagerFilterValues([]string{"swift"}, true, false)

	cases := []struct {
		name           string
		query          string
		args           []any
		wantFoldedIdx  bool
		wantPKeyIdx    bool
		requireBefore8 bool
	}{
		{
			name:           "clock_slot",
			query:          clockSQL,
			args:           []any{mavenManagers, 500, int64(0), 500},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "slot_progress",
			query:          progressSQL,
			args:           []any{mavenManagers, 500, int64(0), 500, int64(1024), "osv-13121", vulnconfig.SlotDerivationKindVulnerability, int64(1700000000)},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "delta_base_candidates",
			query:          baseCandidatesSQL,
			args:           []any{mavenManagers, []string{"op-001-old"}},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "delta_overlaid_clock",
			query:          overlaidClockSQL,
			args:           []any{mavenManagers, 500, int64(0), 500, []string{"op-code-001-old-000", "op-code-001-old-001"}},
			wantFoldedIdx:  true,
			wantPKeyIdx:    true,
			requireBefore8: true,
		},
		{
			name:           "delta_overlaid_slot_progress",
			query:          overlaidProgressSQL,
			args:           []any{mavenManagers, 500, int64(0), 500, int64(1024), "osv-13121", vulnconfig.SlotDerivationKindVulnerability, int64(1700000000), []string{"op-code-001-old-000", "op-code-001-old-001"}},
			wantFoldedIdx:  true,
			wantPKeyIdx:    true,
			requireBefore8: true,
		},
		{
			name:           "resolver_by_name",
			query:          ownedResolverByNameQuery(parts),
			args:           []any{mavenManagers, []string{"org.example:gradle-lib-1", "org.example:maven-lib-2"}},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "resolver_binary_artifact",
			query:          ownedResolverBinaryArtifactQuery(parts),
			args:           []any{mavenManagers, []string{"com.example:sbt-lib-1_2.13"}},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "resolver_pypi",
			query:          ownedResolverPyPIQuery(parts),
			args:           []any{pypiManagers, []string{"foo-bar-1"}},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
		{
			name:           "resolver_swift",
			query:          ownedResolverSwiftQuery(parts),
			args:           []any{swiftManagers},
			wantFoldedIdx:  true,
			requireBefore8: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeSQL, removed := stripOwnedPackageDomainFamilyPredicate(tc.query)
			if removed == 0 {
				t.Fatalf("%s: stripOwnedPackageDomainFamilyPredicate removed 0 predicates", tc.name)
			}
			before := explainOwnedPackagePlan(t, ctx, db, beforeSQL, tc.args)
			after := explainOwnedPackagePlan(t, ctx, db, tc.query, tc.args)

			t.Logf("#13121 PG18 [%s] BEFORE(unpruned): plan=%.3fms exec=%.3fms buffers=%d rows=%d parts=%d(%v) seqScans=%v | AFTER(pruned): plan=%.3fms exec=%.3fms buffers=%d rows=%d parts=%d(%v) seqScans=%v indexes=%v",
				tc.name,
				before.planMS, before.execMS, before.sharedBuffers, before.actualRows, len(before.factRelations), before.factRelations, before.seqScanRelations,
				after.planMS, after.execMS, after.sharedBuffers, after.actualRows, len(after.factRelations), after.factRelations, after.seqScanRelations, after.indexScans)

			if tc.requireBefore8 && len(before.factRelations) != 8 {
				t.Fatalf("%s: BEFORE baseline touched %d partitions (%v), want all 8 (proves unpruned baseline hits every leaf)",
					tc.name, len(before.factRelations), before.factRelations)
			}
			if !slices.Equal(after.factRelations, []string{"fact_records_code"}) {
				t.Fatalf("%s: AFTER plan touched partitions %v, want [fact_records_code] only:\n%s",
					tc.name, after.factRelations, after.rawJSON)
			}
			if len(after.seqScanRelations) != 0 {
				t.Fatalf("%s: AFTER plan used Seq Scan on %v, want zero Seq Scans:\n%s",
					tc.name, after.seqScanRelations, after.rawJSON)
			}
			if tc.wantFoldedIdx && after.foldedIdxScans == 0 {
				t.Fatalf("%s: AFTER plan did not seek fact_records_active_package_dependency_folded_entity_idx (indexes=%v):\n%s",
					tc.name, after.indexScans, after.rawJSON)
			}
			if tc.wantPKeyIdx && after.pkeyScans == 0 {
				t.Fatalf("%s: AFTER plan did not seek fact_records_code_pkey on delta-overlay arm (indexes=%v):\n%s",
					tc.name, after.indexScans, after.rawJSON)
			}
			if after.actualRows == 0 {
				t.Fatalf("%s: returned 0 rows; proof must be non-vacuous", tc.name)
			}

			// Exact EXCEPT 0/0 row parity between BEFORE and AFTER.
			paritySQL := `
WITH before_rows AS MATERIALIZED (` + beforeSQL + `),
     after_rows AS MATERIALIZED (` + tc.query + `)
SELECT (SELECT count(*) FROM after_rows),
       (SELECT count(*) FROM (SELECT * FROM before_rows EXCEPT SELECT * FROM after_rows) AS d_before),
       (SELECT count(*) FROM (SELECT * FROM after_rows EXCEPT SELECT * FROM before_rows) AS d_after)`
			var afterCount, beforeOnly, afterOnly int
			if err := db.QueryRowContext(ctx, paritySQL, tc.args...).Scan(&afterCount, &beforeOnly, &afterOnly); err != nil {
				t.Fatalf("%s EXCEPT parity query: %v", tc.name, err)
			}
			if afterCount == 0 || beforeOnly != 0 || afterOnly != 0 {
				t.Fatalf("%s EXCEPT parity mismatch: after=%d before_only=%d after_only=%d",
					tc.name, afterCount, beforeOnly, afterOnly)
			}
		})
	}
}

func setupOwnedPackage13121NullableSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			is_delta BOOLEAN NOT NULL DEFAULT FALSE, source_commit_sha TEXT NULL,
			delta_baseline_commit_sha TEXT NULL, delta_union_base_commit_sha TEXT NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE owned_target_slot_progress (
			collector_instance_id TEXT NOT NULL,
			derivation_kind TEXT NOT NULL,
			virtual_slot INT NOT NULL,
			last_planned_window_start BIGINT NOT NULL,
			last_planned_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (collector_instance_id, derivation_kind, virtual_slot)
		)`,
		`CREATE TABLE generation_retention_events (
			event_id TEXT PRIMARY KEY,
			scope_id_hash TEXT NOT NULL,
			generation_id_hash TEXT NOT NULL,
			scope_class TEXT NOT NULL,
			policy_scope TEXT NOT NULL,
			policy_revision TEXT NOT NULL,
			reason TEXT NOT NULL,
			row_counts JSONB NOT NULL DEFAULT '{}'::jsonb,
			pruned_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX fact_records_active_package_dependency_folded_entity_idx
			ON fact_records (
				(payload->'entity_metadata'->>'package_manager'),
				((LOWER(TRIM(payload->>'entity_name') COLLATE "C")) COLLATE "default"),
				observed_at ASC,
				fact_id ASC,
				generation_id
			)
			WHERE fact_kind = 'content_entity'
			  AND source_system = 'git'
			  AND payload->>'entity_type' = 'Variable'
			  AND payload->'entity_metadata'->>'config_kind' = 'dependency'`,
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply nullable schema DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func verifyOwnedPackage13121NullableVisibility(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	seed := `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind,
     partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES
    ('scope-null-full', 'repository', 'git', 'null-full', 'git', 'null-full', now(), now(), 'active', 'gen-null-full'),
    ('scope-null-delta', 'repository', 'git', 'null-delta', 'git', 'null-delta', now(), now(), 'active', 'gen-null-delta-head');

INSERT INTO scope_generations
    (scope_id, generation_id, trigger_kind, is_delta, source_commit_sha,
     delta_baseline_commit_sha, delta_union_base_commit_sha,
     observed_at, ingested_at, status, activated_at)
VALUES
    ('scope-null-full', 'gen-null-full', 'snapshot', false, 'sha-full', NULL, NULL, now(), now(), 'active', now()),
    ('scope-null-delta', 'gen-null-delta-base', 'snapshot', false, 'sha-base', NULL, NULL, now() - interval '1 hour', now() - interval '1 hour', 'superseded', now() - interval '1 hour'),
    ('scope-null-delta', 'gen-null-delta-head', 'delta', true, 'sha-head', 'sha-base', 'sha-base', now(), now(), 'active', now());

INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
     collector_kind, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES
    -- Active full-scope rows with NULL domain_family (pre-524 legacy rows)
    ('null-npm', 'scope-null-full', 'gen-null-full', 'content_entity', NULL, 'dep:null:npm',
     'git', 'git', 'null-npm', '2026-12-01T10:00:00Z', now(), FALSE,
     '{"repo_id":"scope-null-full","relative_path":"package.json","entity_type":"Variable","entity_name":"null-family-npm","entity_metadata":{"config_kind":"dependency","package_manager":"npm","value":"1.2.3","lockfile":"true","source_location":"package.json"}}'::jsonb),
    ('null-sbt', 'scope-null-full', 'gen-null-full', 'content_entity', NULL, 'dep:null:sbt',
     'git', 'git', 'null-sbt', '2026-12-01T10:00:01Z', now(), FALSE,
     '{"repo_id":"scope-null-full","relative_path":"build.sbt","entity_type":"Variable","entity_name":"org.example:null-sbt","entity_metadata":{"config_kind":"dependency","package_manager":"sbt","value":"2.0.0","lockfile":"false","source_location":"build.sbt","sbt_cross_version":"binary","sbt_binary_artifact":"org.example:null-sbt_2.13"}}'::jsonb),
    ('null-pypi', 'scope-null-full', 'gen-null-full', 'content_entity', NULL, 'dep:null:pypi',
     'git', 'git', 'null-pypi', '2026-12-01T10:00:02Z', now(), FALSE,
     '{"repo_id":"scope-null-full","relative_path":"requirements.txt","entity_type":"Variable","entity_name":"Null__PyPI","entity_metadata":{"config_kind":"dependency","package_manager":"pypi","value":"3.0.0","lockfile":"true","source_location":"requirements.txt"}}'::jsonb),
    ('null-swift', 'scope-null-full', 'gen-null-full', 'content_entity', NULL, 'dep:null:swift',
     'git', 'git', 'null-swift', '2026-12-01T10:00:03Z', now(), FALSE,
     '{"repo_id":"scope-null-full","relative_path":"Package.resolved","entity_type":"Variable","entity_name":"null-swift","entity_metadata":{"config_kind":"dependency","package_manager":"swift","value":"4.0.0","lockfile":"true","source_location":"https://github.com/example/null-swift.git"}}'::jsonb),
    -- Active full-scope row with populated domain_family = 'code'
    ('code-npm', 'scope-null-full', 'gen-null-full', 'content_entity', 'code', 'dep:code:npm',
     'git', 'git', 'code-npm', '2026-12-01T10:00:04Z', now(), FALSE,
     '{"repo_id":"scope-null-full","relative_path":"package.json","entity_type":"Variable","entity_name":"code-family-npm","entity_metadata":{"config_kind":"dependency","package_manager":"npm","value":"1.0.0","lockfile":"true","source_location":"package.json"}}'::jsonb),
    -- Delta-active scope: surviving base row has NULL domain_family (exercises
    -- both ownedPackageBaseCandidatesActiveQuery and deriveOwnedPackageOverlaidQuery).
    ('null-delta-base', 'scope-null-delta', 'gen-null-delta-base', 'content_entity', NULL, 'dep:delta:base',
     'git', 'git', 'null-delta-base', '2026-12-01T09:00:00Z', now(), FALSE,
     '{"repo_id":"scope-null-delta","relative_path":"unchanged/package.json","entity_type":"Variable","entity_name":"null-delta-base-npm","entity_metadata":{"config_kind":"dependency","package_manager":"npm","value":"5.0.0","lockfile":"true","source_location":"unchanged/package.json"}}'::jsonb),
    ('null-delta-repo', 'scope-null-delta', 'gen-null-delta-head', 'repository', NULL, 'repository:scope-null-delta',
     'git', 'git', 'null-delta-repo', '2026-12-01T11:00:00Z', now(), FALSE,
     '{"path":"/null-delta","delta_generation":true,"delta_relative_paths":["changed/package.json"],"delta_deleted_relative_paths":[]}'::jsonb),
    ('null-delta-head', 'scope-null-delta', 'gen-null-delta-head', 'content_entity', NULL, 'dep:delta:head',
     'git', 'git', 'null-delta-head', '2026-12-01T11:00:01Z', now(), FALSE,
     '{"repo_id":"scope-null-delta","relative_path":"changed/package.json","entity_type":"Variable","entity_name":"null-delta-head-npm","entity_metadata":{"config_kind":"dependency","package_manager":"npm","value":"6.0.0","lockfile":"true","source_location":"changed/package.json"}}'::jsonb);
`
	if _, err := db.ExecContext(ctx, seed); err != nil {
		t.Fatalf("seed nullable domain_family fixture: %v", err)
	}

	store := NewStore(pgshared.SQLDB{DB: db})

	// 1. Clock-slot read (with delta overlay active) must return NULL-family
	//    active rows, code-family active rows, AND the NULL-family surviving
	//    delta base row.
	clockPage, err := store.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
		Ecosystems:                  []string{"npm", "maven", "pypi", "swift"},
		Limit:                       100,
		TargetLimit:                 100,
		VersionSpecific:             true,
		ExpandPackageManagerAliases: true,
		IncludeSBTOwnedTargets:      true,
	})
	if err != nil {
		t.Fatalf("clock ListOwnedPackageDependencyTargets(nullable): %v", err)
	}
	wantNames := []string{
		"code-family-npm",
		"null-delta-base-npm",
		"null-delta-head-npm",
		"null-family-npm",
		"null-swift",
		"Null__PyPI",
		"org.example:null-sbt",
	}
	slices.Sort(wantNames)
	gotClock := make([]string, 0, len(clockPage.Targets))
	for _, target := range clockPage.Targets {
		gotClock = append(gotClock, target.PackageName)
	}
	slices.Sort(gotClock)
	if !slices.Equal(gotClock, wantNames) {
		t.Fatalf("clock nullable targets = %v, want %v", gotClock, wantNames)
	}

	// 2. Slot-progress read (with delta overlay active) must return the exact
	//    same NULL-family and code-family set.
	progressPage, err := store.ListOwnedPackageDependencyTargets(ctx, workflow.OwnedPackageDependencyTargetFilter{
		Ecosystems:                  []string{"npm", "maven", "pypi", "swift"},
		Limit:                       100,
		TargetLimit:                 100,
		VersionSpecific:             true,
		ExpandPackageManagerAliases: true,
		IncludeSBTOwnedTargets:      true,
		SlotProgress: vulnconfig.OwnedTargetSlotSelector{
			CollectorInstanceID: "osv-null-13121",
			DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
			WindowStartUnix:     1700000000,
		},
	})
	if err != nil {
		t.Fatalf("slot-progress ListOwnedPackageDependencyTargets(nullable): %v", err)
	}
	gotProgress := make([]string, 0, len(progressPage.Targets))
	for _, target := range progressPage.Targets {
		gotProgress = append(gotProgress, target.PackageName)
	}
	slices.Sort(gotProgress)
	if !slices.Equal(gotProgress, wantNames) {
		t.Fatalf("slot-progress nullable targets = %v, want %v", gotProgress, wantNames)
	}

	// 3. Owned-package resolver must resolve NULL-family rows across all four
	//    query shapes (by-name, sbt binary-artifact, PyPI, swift).
	resolution, err := store.ResolveOwnedPackageNames(ctx, []NameLookup{
		{Ecosystem: "npm", Name: "null-family-npm"},
		{Ecosystem: "npm", Name: "code-family-npm"},
		{Ecosystem: "maven", Name: "org.example:null-sbt_2.13"},
		{Ecosystem: "pypi", Name: "null-pypi"},
		{Ecosystem: "swift", Name: "github.com/example/null-swift"},
	})
	if err != nil {
		t.Fatalf("ResolveOwnedPackageNames(nullable): %v", err)
	}
	gotResolved := make([]string, 0, len(resolution.Targets))
	for _, target := range resolution.Targets {
		gotResolved = append(gotResolved, target.EntityName)
	}
	slices.Sort(gotResolved)
	wantResolved := []string{
		"Null__PyPI",
		"code-family-npm",
		"null-family-npm",
		"null-swift",
		"org.example:null-sbt",
	}
	if !slices.Equal(gotResolved, wantResolved) {
		t.Fatalf("resolved nullable targets = %v, want %v", gotResolved, wantResolved)
	}
}
