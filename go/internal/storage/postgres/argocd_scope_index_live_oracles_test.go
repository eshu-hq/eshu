// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

const legacy11942ArgoCDGeneratorConfigFactRecordsFirstPageQuery = legacy11942ArgoCDGeneratorConfigFactRecordsQuery + "\nLIMIT $2"

func hasArgoCDScopeIndexScan(plan string) bool {
	return strings.Contains(plan, "Index Scan using argocd_manifest_scope_index_pkey") ||
		strings.Contains(plan, "Index Scan using argocd_manifest_scope_index_generation_idx") ||
		strings.Contains(plan, "Index Only Scan using argocd_manifest_scope_index_pkey") ||
		strings.Contains(plan, "Index Only Scan using argocd_manifest_scope_index_generation_idx")
}

func checkArgoCDIndexedProbePlan(plan string) error {
	if strings.Contains(plan, "fact_records") {
		return fmt.Errorf("indexed probe touched fact_records:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on argocd_manifest_scope_index") {
		return fmt.Errorf("indexed probe Seq Scanned argocd_manifest_scope_index:\n%s", plan)
	}
	if !hasArgoCDScopeIndexScan(plan) {
		return fmt.Errorf("indexed probe did not use an index scan on argocd_manifest_scope_index:\n%s", plan)
	}
	return nil
}

func checkArgoCDConfigNarrowedPlan(plan string) error {
	if strings.Contains(plan, "Seq Scan on argocd_manifest_scope_index") {
		return fmt.Errorf("generator config plan Seq Scanned argocd_manifest_scope_index:\n%s", plan)
	}
	if !hasArgoCDScopeIndexScan(plan) {
		return fmt.Errorf("generator config plan did not use an index scan on argocd_manifest_scope_index:\n%s", plan)
	}
	if !strings.Contains(plan, "Index Scan using fact_records_scope_generation_idx") &&
		!strings.Contains(plan, "Index Scan using fact_records_code_scope_id_generation_id_fact_kind_observed_idx") {
		return fmt.Errorf("generator config plan did not use fact_records_scope_generation_idx (or fact_records_code leaf partition index):\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan on fact_records") {
		return fmt.Errorf("generator config plan Seq Scanned fact_records:\n%s", plan)
	}
	return nil
}

func checkArgoCDParitySampleCursorPlan(plan string) error {
	if strings.Contains(plan, "Seq Scan on argocd_manifest_scope_index") {
		return fmt.Errorf("parity sample plan Seq Scanned argocd_manifest_scope_index:\n%s", plan)
	}
	if strings.Contains(plan, "Sort") || strings.Contains(plan, "top-N heapsort") {
		return fmt.Errorf("parity sample plan sorted instead of PK index-order scan:\n%s", plan)
	}
	if !strings.Contains(plan, "Index Scan using argocd_manifest_scope_index_pkey") &&
		!strings.Contains(plan, "Index Only Scan using argocd_manifest_scope_index_pkey") {
		return fmt.Errorf("parity sample plan did not use argocd_manifest_scope_index_pkey:\n%s", plan)
	}
	return nil
}

func proveArgoCDParitySampleCursorPlan(t *testing.T, ctx context.Context, database *sql.DB, conn *sql.Conn) {
	t.Helper()
	startPlan := argoCDExplainBoundsShape(t, ctx, database, backfill.ListArgoCDManifestScopeIndexParitySampleQuery, "", "", 64)
	t.Logf("EXPLAIN ListArgoCDManifestScopeIndexParitySampleQuery (cursor='', '', limit=64):\n%s", startPlan)
	if err := checkArgoCDParitySampleCursorPlan(startPlan); err != nil {
		t.Fatalf("parity sample initial cursor plan invalid: %v", err)
	}
	midPlan := argoCDExplainBoundsShape(t, ctx, database, backfill.ListArgoCDManifestScopeIndexParitySampleQuery, "git-repository-scope:repo-filler-050", "gen-filler-050", 64)
	t.Logf("EXPLAIN ListArgoCDManifestScopeIndexParitySampleQuery (mid-cursor, limit=64):\n%s", midPlan)
	if err := checkArgoCDParitySampleCursorPlan(midPlan); err != nil {
		t.Fatalf("parity sample mid-cursor plan invalid: %v", err)
	}
	argoCDAssertPreparedPlans(t, ctx, conn, [][3]string{
		{
			"ListArgoCDManifestScopeIndexParitySampleQuery",
			backfill.ListArgoCDManifestScopeIndexParitySampleQuery,
			"'git-repository-scope:repo-filler-050'::text, 'gen-filler-050'::text, 64",
		},
	}, checkArgoCDParitySampleCursorPlan)
}

func seed11942FillerRepos(t *testing.T, ctx context.Context, database *sql.DB, baseTime time.Time) ([]backfill.ScopeGenerationPartition, []string) {
	t.Helper()
	var heavyParts []backfill.ScopeGenerationPartition
	var heavyRepoIDs []string
	body := strings.Repeat("package service // non-argocd filler source line without yaml or argoproj\n", 24)
	for i := 0; i < 200; i++ {
		repoID := fmt.Sprintf("repo-filler-%03d", i)
		scopeID := scope.GitRepositoryScopePrefix + repoID
		genID := fmt.Sprintf("gen-filler-%03d", i)
		argoCDSeedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "active", sql.NullString{String: genID, Valid: true}, baseTime)
		if i < 50 {
			heavyParts = append(heavyParts, backfill.ScopeGenerationPartition{ScopeID: scopeID, GenerationID: genID})
			heavyRepoIDs = append(heavyRepoIDs, repoID)
			if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT $1 || '-' || gs, $2, $3, 'content', fact_domain_family('content'), $1 || '-' || gs, 'git', $1 || '-' || gs, $4, $4,
       jsonb_build_object('repo_id', $5::text, 'content_path', 'src/mod_' || gs || '.go', 'content_body', $6::text)
FROM generate_series(1, 100) AS gs`,
				"f-fill-"+genID, scopeID, genID, baseTime, repoID, body); err != nil {
				t.Fatalf("seed heavy filler repo %d: %v", i, err)
			}
			continue
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'content', fact_domain_family('content'), $1, 'git', $1, $4, $4, $5::jsonb)`,
			"f-fill-"+genID, scopeID, genID, baseTime,
			fmt.Sprintf(`{"repo_id":%q,"content_path":"src/main.go","content_body":"package main"}`, repoID)); err != nil {
			t.Fatalf("seed filler fact %d: %v", i, err)
		}
	}
	return heavyParts, heavyRepoIDs
}

// proveBackfillNeverClobbersPendingRetryTrue reproduces the exact production
// READ COMMITTED race: a pending retry transaction inserts TRUE into
// argocd_manifest_scope_index (holding only FOR KEY SHARE on scope_generations)
// while a concurrent BackfillArgoCDManifestScopeIndex worker scans NOT EXISTS
// before the retry commits, locks scope_generations FOR NO KEY UPDATE, computes
// FALSE, blocks on the PK conflict until the retry commits, and then executes
// ON CONFLICT (scope_id, generation_id) DO UPDATE. Monotonic OR must preserve
// TRUE and the pending retry's generator_config_paths.
func proveBackfillNeverClobbersPendingRetryTrue(t *testing.T, ctx context.Context, database *sql.DB, baseTime time.Time) {
	t.Helper()
	const scopeID, genID = "git-repository-scope:repo-race-true", "gen-race-true"
	argoCDSeedLiveScopeGen(t, ctx, database, scopeID, "repository", genID, "pending", sql.NullString{}, baseTime)

	// 1. Pending retry starts an uncommitted READ COMMITTED transaction and
	// inserts TRUE into argocd_manifest_scope_index.
	retryTx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin pending retry tx: %v", err)
	}
	defer func() { _ = retryTx.Rollback() }()
	if err := backfill.UpsertArgoCDManifestScopeIndex(ctx, retryTx, backfill.ArgoCDManifestScopeIndexEntry{
		ScopeID:              scopeID,
		GenerationID:         genID,
		HasArgoCDManifest:    true,
		HasGeneratorConfig:   true,
		GeneratorConfigPaths: []string{"apps/appset.yaml"},
	}, "", baseTime); err != nil {
		t.Fatalf("pending retry UpsertArgoCDManifestScopeIndex(TRUE): %v", err)
	}

	// 2. Concurrent backfill worker runs in READ COMMITTED: NOT EXISTS does not
	// see retryTx's uncommitted row, FOR NO KEY UPDATE succeeds alongside
	// retryTx's FOR KEY SHARE, and INSERT ... ON CONFLICT blocks on retryTx's xid.
	type backfillResult struct {
		affected int64
		err      error
	}
	done := make(chan backfillResult, 1)
	go func() {
		res, execErr := database.ExecContext(ctx, backfill.BackfillArgoCDManifestScopeIndexBatchQuery, 10, baseTime.Add(time.Second))
		if execErr != nil {
			done <- backfillResult{err: execErr}
			return
		}
		n, rowsErr := res.RowsAffected()
		done <- backfillResult{affected: n, err: rowsErr}
	}()

	// Wait until the backfill worker is blocked waiting on retryTx's lock so
	// the ON CONFLICT DO UPDATE path is guaranteed to fire.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM pg_stat_activity
WHERE datname = current_database()
  AND pid <> pg_backend_pid()
  AND wait_event_type = 'Lock'
  AND query LIKE '%WITH candidates AS MATERIALIZED%'`).Scan(&waiting); err != nil {
			t.Fatalf("poll waiting backfill worker: %v", err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for backfill worker to block on uncommitted pending retry row")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 3. Commit the pending retry; the backfill worker unblocks, hits ON
	// CONFLICT (scope_id, generation_id) DO UPDATE, and its monotonic WHERE
	// guard skips the stale FALSE overwrite cleanly (affected == 0).
	if err := retryTx.Commit(); err != nil {
		t.Fatalf("commit pending retry tx: %v", err)
	}
	gotRes := <-done
	if gotRes.err != nil || gotRes.affected != 0 {
		t.Fatalf("racing backfill result = (%+v), want affected=0 err=nil (monotonic WHERE skips stale FALSE)", gotRes)
	}

	var hasArgo, hasCfg bool
	var pathCount int
	if err := database.QueryRowContext(ctx, `
SELECT has_argocd_manifest, has_generator_config, cardinality(generator_config_paths)
FROM argocd_manifest_scope_index
WHERE scope_id = $1 AND generation_id = $2`, scopeID, genID).Scan(&hasArgo, &hasCfg, &pathCount); err != nil {
		t.Fatalf("read post-race row: %v", err)
	}
	if !hasArgo || !hasCfg || pathCount != 1 {
		t.Fatalf("post-race row = (has_argocd=%v, has_cfg=%v, paths=%d), want (true, true, 1)", hasArgo, hasCfg, pathCount)
	}
}

const legacy11942ArgoCDGeneratorConfigFactRecordsQuery = `WITH candidate_scopes AS (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    JOIN unnest($1::text[]) AS target(repo_id)
      ON scope.scope_id = 'git-repository-scope:' || target.repo_id
    UNION
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id NOT LIKE 'git-repository-scope:%'
      AND (scope.scope_kind IN ('repository', '') OR scope.scope_kind IS NULL)
),
config_repo_generations AS MATERIALIZED (
    SELECT
        scope.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id,
        kinds.fact_kind
    FROM candidate_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
    CROSS JOIN (VALUES ('content'::text), ('file'::text)) AS kinds(fact_kind)
    WHERE COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
)
SELECT
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload
FROM config_repo_generations AS latest
JOIN fact_records AS fact
  ON fact.scope_id = latest.scope_id
 AND fact.generation_id = latest.generation_id
 AND fact.fact_kind = latest.fact_kind
WHERE fact.fact_kind IN ('content', 'file')
  AND fact.payload->>'repo_id' = ANY($1)
  AND (
        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
      )
ORDER BY fact.observed_at ASC, fact.fact_id ASC`

// indexedBearingReadQuery projects the exact (scope_id, generation_id) set
// that LoadArgoCDBearingPartitions returns by combining the indexed fast path
// with the unindexed legacy fallback arm, so Postgres EXCEPT ALL compares it
// directly against legacy and delta-effective oracles.
const indexedBearingReadQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id, generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id AND latest.generation_id = requested.generation_id
LEFT JOIN argocd_manifest_scope_index AS idx
  ON idx.scope_id = requested.scope_id AND idx.generation_id = requested.generation_id
WHERE latest.generation_id IS NOT NULL
  AND (
    idx.has_argocd_manifest IS TRUE
    OR (
      idx.scope_id IS NULL
      AND EXISTS (
        SELECT 1
        FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
        CROSS JOIN LATERAL (
          SELECT 1 FROM fact_records AS fact
          WHERE fact.scope_id = requested.scope_id
            AND fact.generation_id = requested.generation_id
            AND fact.fact_kind = kinds.fact_kind
            AND (
              lower(fact.payload::text) LIKE '%argoproj.io%'
              OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0)
              OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0)
              OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
            )
          LIMIT 1
        ) AS matched
      )
    )
  )`

// deltaEffectiveBearingOracleQuery evaluates the effective generation (own
// generation OR resolved #7797 base full generation for deltas) directly from
// fact_records.
const deltaEffectiveBearingOracleQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id, generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id AND latest.generation_id = requested.generation_id
JOIN scope_generations AS g
  ON g.scope_id = requested.scope_id AND g.generation_id = requested.generation_id
LEFT JOIN LATERAL (
    SELECT base.generation_id
    FROM scope_generations AS base
    WHERE g.is_delta
      AND COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), '')) <> ''
      AND base.scope_id = g.scope_id
      AND base.is_delta = FALSE
      AND base.activated_at IS NOT NULL
      AND base.status IN ('active', 'completed', 'superseded')
      AND base.source_commit_sha = COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''))
    ORDER BY (base.status IN ('active', 'completed')) DESC, base.ingested_at DESC, base.generation_id DESC
    LIMIT 1
) AS resolved_base ON TRUE
WHERE latest.generation_id IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM unnest(ARRAY[requested.generation_id, resolved_base.generation_id]::text[]) AS gens(gen_id)
    CROSS JOIN unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
    CROSS JOIN LATERAL (
      SELECT 1 FROM fact_records AS fact
      WHERE gens.gen_id IS NOT NULL
        AND fact.scope_id = requested.scope_id
        AND fact.generation_id = gens.gen_id
        AND fact.fact_kind = kinds.fact_kind
        AND (
          lower(fact.payload::text) LIKE '%argoproj.io%'
          OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0)
          OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0)
          OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
        )
      LIMIT 1
    ) AS matched
  )`
