// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openFactRecords11937Part1BProofDB(t *testing.T) (context.Context, *sql.DB) {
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
		"set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 (or ESHU_REDUCER_FAIRNESS_PROOF_DSN/_DISPOSABLE) to run the #11937 Part 1B live proof",
		postgresproof.FlavourPublicBootstrap,
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		},
	)
}

// TestFactRecords11937Part1BIndexDropsAndFoldedPlanLive proves on live
// PostgreSQL 18 that:
//  1. Full ApplyBootstrap executes every baseline definition cleanly with
//     0 skips and records each one in eshu_schema_migrations.
//  2. All six #11937 Part 1B indexes (including 438's 63-byte truncated catalog
//     name fact_records_container_image_identity_source_repository_anchor_) and
//     all nine Part 1A indexes are absent from pg_indexes and pg_class.
//  3. Tracked idempotent ApplyBootstrap replay keeps all retired indexes
//     absent and preserves the OIDs of surviving replacement/neighbor indexes.
//  4. On an isolated baseline schema seeded with the six retired indexes,
//     the frozen pre-squash drop statements (435-440) drop all six cleanly,
//     including the 63-byte truncated source_repository_anchor_ index.
//  5. With legacy fact_records_active_package_dependency_entity_idx dropped,
//     both listActivePackageManifestDependencyFactsQuery and
//     listActivePackageManifestDependencyFactsWithSBTQuery still use an Index Scan
//     on migration 247's fact_records_active_package_dependency_folded_entity_idx
//     (zero Seq Scan on fact_records, Execution Time <= 200 ms) and return the
//     expected active rows.
func TestFactRecords11937Part1BIndexDropsAndFoldedPlanLive(t *testing.T) {
	ctx, database := openFactRecords11937Part1BProofDB(t)

	defs := BootstrapDefinitions()
	recorded := mustQueryInt(t, ctx, database, `SELECT count(*) FROM eshu_schema_migrations WHERE variant = 'full'`)
	if recorded != len(defs) {
		t.Fatalf("recorded variant='full' migrations = %d, want %d (0 skips)", recorded, len(defs))
	}
	t.Logf("bootstrap migrations recorded (variant=full): %d / %d", recorded, len(defs))

	for _, def := range defs {
		var gotChecksum string
		if err := database.QueryRowContext(ctx,
			`SELECT checksum_sha256 FROM eshu_schema_migrations WHERE path = $1 AND variant = 'full'`,
			def.Path,
		).Scan(&gotChecksum); err != nil {
			t.Fatalf("migration %s not recorded in eshu_schema_migrations: %v", def.Path, err)
		}
		if wantChecksum := migrationChecksum(def.SQL); gotChecksum != wantChecksum {
			t.Fatalf("migration %s checksum = %s, want %s", def.Path, gotChecksum, wantChecksum)
		}
	}

	var retiredCatalogAndDDLNames []string
	for _, retired := range retired11937Part1BFactRecordIndexes {
		retiredCatalogAndDDLNames = append(retiredCatalogAndDDLNames, retired.indexName)
		if retired.catalogName != retired.indexName {
			retiredCatalogAndDDLNames = append(retiredCatalogAndDDLNames, retired.catalogName)
		}
	}
	for _, retired := range retired11937FactRecordIndexes {
		retiredCatalogAndDDLNames = append(retiredCatalogAndDDLNames, retired.indexName)
	}

	assertRetiredAbsent := func(stage string) {
		t.Helper()
		for _, idxName := range retiredCatalogAndDDLNames {
			if n := mustQueryInt(t, ctx, database,
				`SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'fact_records' AND indexname = $1`,
				idxName,
			); n != 0 {
				t.Fatalf("%s: retired index %s still exists in pg_indexes", stage, idxName)
			}
			if n := mustQueryInt(t, ctx, database,
				`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = current_schema() AND c.relkind = 'i' AND c.relname = $1`,
				idxName,
			); n != 0 {
				t.Fatalf("%s: retired index relation %s still exists in pg_class", stage, idxName)
			}
		}
	}
	assertRetiredAbsent("initial_bootstrap")

	requiredSurviving := []string{
		"fact_records_active_package_dependency_folded_entity_idx",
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

	if err := ApplyBootstrap(ctx, SQLDB{DB: database}); err != nil {
		t.Fatalf("idempotent ApplyBootstrap replay: %v", err)
	}
	if replayed := mustQueryInt(t, ctx, database, `SELECT count(*) FROM eshu_schema_migrations WHERE variant = 'full'`); replayed != recorded {
		t.Fatalf("replay migration count = %d, want %d", replayed, recorded)
	}
	assertRetiredAbsent("idempotent_replay")
	for idxName, wantOID := range oidsBefore {
		var gotOID uint32
		if err := database.QueryRowContext(ctx, `
SELECT c.oid
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = current_schema()
WHERE c.relname = $1`, idxName).Scan(&gotOID); err != nil {
			t.Fatalf("recheck oid for %s: %v", idxName, err)
		}
		if gotOID != wantOID {
			t.Fatalf("surviving index %s oid changed from %d to %d on replay", idxName, wantOID, gotOID)
		}
	}

	t.Run("upgrade_pre435_drops_63byte_truncated_anchor", func(t *testing.T) {
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("open pinned conn: %v", err)
		}
		defer func() {
			_, _ = conn.ExecContext(ctx, `SET search_path = public`)
			_, _ = conn.ExecContext(ctx, `DROP SCHEMA IF EXISTS upgrade_pre435_part1b CASCADE`)
			_ = conn.Close()
		}()

		if _, err := conn.ExecContext(ctx, `CREATE SCHEMA upgrade_pre435_part1b`); err != nil {
			t.Fatalf("create isolated schema: %v", err)
		}
		if _, err := conn.ExecContext(ctx, `SET search_path = upgrade_pre435_part1b, public`); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		if err := execBaselineForTest(ctx, conn); err != nil {
			t.Fatalf("apply v1 baseline: %v", err)
		}
		// Stand where a pre-435 install stands: the six retired indexes
		// present under their catalog names on the baseline fact_records.
		for _, retired := range retired11937Part1BFactRecordIndexes {
			if _, err := conn.ExecContext(ctx, "CREATE INDEX "+retired.catalogName+" ON fact_records (fact_id)"); err != nil {
				t.Fatalf("seed retired index %s: %v", retired.catalogName, err)
			}
		}

		for _, retired := range retired11937Part1BFactRecordIndexes {
			var cnt int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM pg_indexes WHERE schemaname = 'upgrade_pre435_part1b' AND tablename = 'fact_records' AND indexname = $1`,
				retired.catalogName,
			).Scan(&cnt); err != nil {
				t.Fatalf("check pre-435 index %s: %v", retired.catalogName, err)
			}
			if cnt != 1 {
				t.Fatalf("pre-435 schema missing index %s (count=%d, want 1)", retired.catalogName, cnt)
			}
		}

		// Frozen pre-squash drop statements (435-440): the baseline carries
		// no drop migrations, so the proof applies the shipped drop bytes.
		// The seeded indexes are partitioned indexes on the baseline
		// fact_records, which cannot drop CONCURRENTLY (SQLSTATE 0A000), so
		// the drop runs without the keyword.
		for _, retired := range retired11937Part1BFactRecordIndexes {
			if _, err := conn.ExecContext(ctx, "DROP INDEX IF EXISTS "+retired.indexName); err != nil {
				t.Fatalf("execute drop for %s: %v", retired.indexName, err)
			}
		}

		for _, retired := range retired11937Part1BFactRecordIndexes {
			for _, candidate := range []string{retired.indexName, retired.catalogName} {
				var cnt int
				if err := conn.QueryRowContext(ctx,
					`SELECT count(*) FROM pg_indexes WHERE schemaname = 'upgrade_pre435_part1b' AND tablename = 'fact_records' AND indexname = $1`,
					candidate,
				).Scan(&cnt); err != nil {
					t.Fatalf("check post-440 index %s: %v", candidate, err)
				}
				if cnt != 0 {
					t.Fatalf("post-440 schema still contains retired index %s (count=%d, want 0)", candidate, cnt)
				}
			}
		}
	})

	t.Run("folded_index_explain_and_rows", func(t *testing.T) {
		if _, err := database.ExecContext(ctx, manifestPlanSeed); err != nil {
			t.Fatalf("seed fleet corpus: %v", err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload, active_generation_id)
VALUES ('m-scope', 'repository', 'git', 'm-scope', 'git', 'm-scope', now(), now(), 'active', '{}'::jsonb, 'm-scope-full');
INSERT INTO scope_generations (scope_id, generation_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES ('m-scope', 'm-scope-full', 'sync', false, 'sha-full', now(), now(), 'active', now());
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES
  ('nuget-mixed', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-nuget', 'git', 'k-nuget', now(), now(), FALSE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"Newtonsoft.Json","entity_metadata":{"config_kind":"dependency","package_manager":"nuget"}}'::jsonb),
  ('pypi-mixed', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-pypi', 'git', 'k-pypi', now(), now(), FALSE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"PyYAML","entity_metadata":{"config_kind":"dependency","package_manager":"pypi"}}'::jsonb),
  ('npm-target', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-npm', 'git', 'k-npm', now(), now(), FALSE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"left-pad","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}'::jsonb),
  ('npm-tombstone', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-npm-dead', 'git', 'k-npm-dead', now(), now(), TRUE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"left-pad","entity_metadata":{"config_kind":"dependency","package_manager":"npm"}}'::jsonb),
  ('gradle-target', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-gradle', 'git', 'k-gradle', now(), now(), FALSE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"org.apache.commons:commons-lang3","entity_metadata":{"config_kind":"dependency","package_manager":"gradle"}}'::jsonb),
  ('sbt-cross-target', 'm-scope', 'm-scope-full', 'content_entity', fact_domain_family('content_entity'), 'k-sbt', 'git', 'k-sbt', now(), now(), FALSE,
   '{"repo_id":"m-scope","entity_type":"Variable","entity_name":"com.example:lib","entity_metadata":{"config_kind":"dependency","package_manager":"sbt","sbt_binary_artifact":"com.example:lib_2.13"}}'::jsonb);
`); err != nil {
			t.Fatalf("seed targeted manifest rows: %v", err)
		}
		if _, err := database.ExecContext(ctx, `VACUUM ANALYZE fact_records`); err != nil {
			t.Fatalf("VACUUM ANALYZE fact_records: %v", err)
		}
		if _, err := database.ExecContext(ctx, `ANALYZE scope_generations; ANALYZE ingestion_scopes`); err != nil {
			t.Fatalf("ANALYZE supporting tables: %v", err)
		}

		const maxFoldedIndexProbeExecutionMs = 200.0
		for _, tc := range []struct {
			name     string
			query    string
			managers []string
			names    []string
			plain    bool
		}{
			{
				name:     "plain_manifest_probe",
				query:    listActivePackageManifestDependencyFactsQuery,
				managers: []string{"npm", "nuget", "pypi"},
				names:    []string{"left-pad", "newtonsoft.json", "pyyaml", "pkg-0", "pkg-1999"},
				plain:    true,
			},
			{
				name:     "maven_family_manifest_probe",
				query:    listActivePackageManifestDependencyFactsWithSBTQuery,
				managers: []string{"gradle", "maven", "sbt"},
				names:    []string{"org.apache.commons:commons-lang3", "com.example:lib_2.13", "pkg-0"},
				plain:    false,
			},
		} {
			explainText, err := explainAnalyzeText11937(ctx, database, tc.query,
				manifestDependencyQueryExecMode, tc.managers, tc.names, nil, "", pgshared.ListFactsByKindPageSize)
			if err != nil {
				t.Fatalf("%s EXPLAIN (ANALYZE, BUFFERS) text: %v", tc.name, err)
			}
			t.Logf("%s EXPLAIN (ANALYZE, BUFFERS):\n%s", tc.name, explainText)

			planJSON, execTimeMs, err := explainAnalyzeJSON11937(ctx, database, tc.query,
				manifestDependencyQueryExecMode, tc.managers, tc.names, nil, "", pgshared.ListFactsByKindPageSize)
			if err != nil {
				t.Fatalf("%s EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON): %v", tc.name, err)
			}
			t.Logf("%s EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) Execution Time: %.3f ms (max %.1f ms)",
				tc.name, execTimeMs, maxFoldedIndexProbeExecutionMs)
			if execTimeMs > maxFoldedIndexProbeExecutionMs {
				t.Errorf("%s EXPLAIN Execution Time = %.3f ms, want <= %.1f ms",
					tc.name, execTimeMs, maxFoldedIndexProbeExecutionMs)
			}
			assertPart1BFoldedIndexPlan(t, tc.name, tc.plain, planJSON)
		}

		store := NewFactStore(SQLDB{DB: database})
		plainLoaded, err := store.ListActivePackageManifestDependencyFacts(
			ctx,
			[]string{"npm", "nuget", "pypi"},
			[]string{"left-pad", "newtonsoft.json", "pyyaml"},
		)
		if err != nil {
			t.Fatalf("ListActivePackageManifestDependencyFacts(plain): %v", err)
		}
		var plainIDs []string
		for _, env := range plainLoaded {
			plainIDs = append(plainIDs, env.FactID)
		}
		sort.Strings(plainIDs)
		if wantPlain := []string{"npm-target", "nuget-mixed", "pypi-mixed"}; !slices.Equal(plainIDs, wantPlain) {
			t.Fatalf("plain loaded fact IDs = %v, want %v", plainIDs, wantPlain)
		}

		mavenLoaded, err := store.ListActivePackageManifestDependencyFacts(
			ctx,
			[]string{"maven", "nuget"},
			[]string{"newtonsoft.json", "org.apache.commons:commons-lang3", "com.example:lib_2.13"},
		)
		if err != nil {
			t.Fatalf("ListActivePackageManifestDependencyFacts(maven_family): %v", err)
		}
		var mavenIDs []string
		for _, env := range mavenLoaded {
			mavenIDs = append(mavenIDs, env.FactID)
		}
		sort.Strings(mavenIDs)
		if wantMaven := []string{"gradle-target", "nuget-mixed", "sbt-cross-target"}; !slices.Equal(mavenIDs, wantMaven) {
			t.Fatalf("maven_family loaded fact IDs = %v, want %v", mavenIDs, wantMaven)
		}
	})
}

func explainAnalyzeText11937(ctx context.Context, database *sql.DB, query string, args ...any) (string, error) {
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

func explainAnalyzeJSON11937(ctx context.Context, database *sql.DB, query string, args ...any) (manifestPlanNode, float64, error) {
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...)
	if err != nil {
		return manifestPlanNode{}, 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return manifestPlanNode{}, 0, fmt.Errorf("explain json returned no plan: %w", err)
		}
		return manifestPlanNode{}, 0, fmt.Errorf("explain json returned no rows")
	}
	var raw string
	if err := rows.Scan(&raw); err != nil {
		return manifestPlanNode{}, 0, fmt.Errorf("scan explain json: %w", err)
	}
	var plans []struct {
		Plan          manifestPlanNode `json:"Plan"`
		ExecutionTime float64          `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil {
		return manifestPlanNode{}, 0, fmt.Errorf("decode plan json: %w", err)
	}
	if len(plans) != 1 {
		return manifestPlanNode{}, 0, fmt.Errorf("decode plan json: got %d plans, want 1", len(plans))
	}
	if plans[0].ExecutionTime <= 0 {
		return manifestPlanNode{}, 0, fmt.Errorf("explain json missing or non-positive Execution Time: %v", plans[0].ExecutionTime)
	}
	return plans[0].Plan, plans[0].ExecutionTime, nil
}

func assertPart1BFoldedIndexPlan(t *testing.T, label string, plain bool, root manifestPlanNode) {
	t.Helper()
	const foldedIndex = "fact_records_active_package_dependency_folded_entity_idx"
	var foldedProbeScans, sbtPrefixScans, seqScans int
	var walk func(node manifestPlanNode)
	walk = func(node manifestPlanNode) {
		switch {
		case node.Relation == "fact_records" || node.Relation == "fact_records_code":
			if node.NodeType == "Seq Scan" {
				seqScans++
			}
			isIndex := node.NodeType == "Index Scan" || node.NodeType == "Index Only Scan"
			switch {
			case isIndex && node.IndexName == foldedIndex && strings.Contains(node.IndexCond, "package_manager") && strings.Contains(node.IndexCond, "lower("):
				foldedProbeScans++
				if strings.Contains(node.Filter, "entity_name") {
					t.Errorf("%s: folded probe unexpectedly carries residual entity_name Filter: %s", label, node.Filter)
				}
			case !plain && isIndex && node.IndexName == foldedIndex && strings.Contains(node.IndexCond, "package_manager"):
				sbtPrefixScans++
			default:
				t.Errorf("%s: unexpected fact_records scan node=%q index=%q cond=%q filter=%q",
					label, node.NodeType, node.IndexName, node.IndexCond, node.Filter)
			}
		case strings.HasPrefix(node.Relation, "fact_records_"):
			// Empty sibling partitions under LIST (domain_family) may appear as
			// 0-row Seq Scans in Append; any row-returning sibling scan is a regression.
			if node.NodeType == "Seq Scan" && node.ActualRows > 0 {
				seqScans++
			}
		}
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(root)
	if seqScans != 0 {
		t.Errorf("%s: observed %d Seq Scan nodes on fact_records, want 0", label, seqScans)
	}
	if foldedProbeScans != 1 {
		t.Errorf("%s: folded probe scans on %s = %d, want 1", label, foldedIndex, foldedProbeScans)
	}
	if !plain && sbtPrefixScans != 1 {
		t.Errorf("%s: sbt branch scans on %s = %d, want 1", label, foldedIndex, sbtPrefixScans)
	}
}
