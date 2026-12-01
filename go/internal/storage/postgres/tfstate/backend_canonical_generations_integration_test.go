// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// pre11901ListTerraformBackendCanonicalRowsQuery is the exact pre-#11901
// canonical SQL shape used strictly as the baseline oracle in the row-set
// equivalence differential below.
const pre11901ListTerraformBackendCanonicalRowsQuery = `
WITH backend_generations AS (
    SELECT DISTINCT
        fact.payload->>'repo_id' AS repo_id,
        fact.scope_id,
        fact.generation_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'file'
      AND fact.source_system = 'git'
      AND generation.status = 'active'
      AND CASE
            WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END > 0
),
repo_local_paths AS MATERIALIZED (
    SELECT DISTINCT ON (repository.scope_id, repository.generation_id, repository.payload->>'repo_id')
        repository.scope_id,
        repository.generation_id,
        repository.payload->>'repo_id' AS repo_id,
        COALESCE(repository.payload->>'local_path', repository.source_uri, '') AS repo_local_path
    FROM fact_records AS repository
    WHERE repository.fact_kind = 'repository'
      AND repository.source_system = 'git'
      AND repository.scope_id IN (SELECT scope_id FROM backend_generations)
    ORDER BY
        repository.scope_id,
        repository.generation_id,
        repository.payload->>'repo_id',
        repository.observed_at DESC,
        repository.fact_id DESC
)
SELECT
    backend.repo_id                                           AS repo_id,
    fact.scope_id                                             AS scope_id,
    fact.generation_id                                        AS generation_id,
    fact.observed_at                                          AS observed_at,
    COALESCE(repo_local_paths.repo_local_path, '')             AS repo_local_path,
    jsonb_build_object(
        'terraform_backends', COALESCE(fact.payload->'parsed_file_data'->'terraform_backends', '[]'::jsonb),
        'terraform_variables', COALESCE(fact.payload->'parsed_file_data'->'terraform_variables', '[]'::jsonb),
        'terraform_locals', COALESCE(fact.payload->'parsed_file_data'->'terraform_locals', '[]'::jsonb)
    )                                                         AS terraform_backend_context
FROM backend_generations AS backend
JOIN fact_records AS fact
  ON fact.scope_id = backend.scope_id
 AND fact.generation_id = backend.generation_id
 AND fact.payload->>'repo_id' = backend.repo_id
LEFT JOIN repo_local_paths
  ON repo_local_paths.scope_id = backend.scope_id
 AND repo_local_paths.generation_id = backend.generation_id
 AND repo_local_paths.repo_id = backend.repo_id
WHERE fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND (
      CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_variables') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_variables')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_locals') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_locals')
        ELSE 0
      END
  ) > 0
ORDER BY backend.repo_id ASC, fact.scope_id ASC, fact.generation_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// TestTerraformBackendCanonicalQueriesConstrainRepoLocalPathsByGeneration pins
// the #11901 query shape for both canonical Terraform backend readers:
// backend_generations is MATERIALIZED, repo_local_paths joins distinct
// (scope_id, generation_id) pairs rather than scanning every historical
// generation of a scope, and backend_with_path pre-joins repo_local_paths
// before the outer fact_records arm.
func TestTerraformBackendCanonicalQueriesConstrainRepoLocalPathsByGeneration(t *testing.T) {
	t.Parallel()

	queries := []struct {
		name string
		sql  string
	}{
		{"listTerraformBackendCanonicalRowsQuery", listTerraformBackendCanonicalRowsQuery},
		{"ActiveTerraformBackendCanonicalQuery", ActiveTerraformBackendCanonicalQuery},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			required := []string{
				"WITH backend_generations AS MATERIALIZED (",
				"repo_local_paths AS MATERIALIZED (",
				"SELECT DISTINCT scope_id, generation_id",
				"FROM backend_generations",
				") AS bg",
				"JOIN fact_records AS repository",
				"repository.scope_id = bg.scope_id",
				"repository.generation_id = bg.generation_id",
				"backend_with_path AS MATERIALIZED (",
				"FROM backend_with_path AS backend",
			}
			for _, fragment := range required {
				if !strings.Contains(tc.sql, fragment) {
					t.Errorf("%s missing required fragment %q", tc.name, fragment)
				}
			}
			if strings.Contains(tc.sql, "repository.scope_id IN (SELECT scope_id FROM backend_generations)") {
				t.Errorf("%s still contains unconstrained scope_id IN subquery in repo_local_paths", tc.name)
			}
			if outerIdx := strings.Index(tc.sql, "FROM backend_with_path AS backend"); outerIdx >= 0 {
				if strings.Contains(tc.sql[outerIdx:], "LEFT JOIN repo_local_paths") {
					t.Errorf("%s still joins repo_local_paths in the outer SELECT instead of pre-joining in backend_with_path", tc.name)
				}
			}
		})
	}
}

type canonicalBackendDifferentialRow struct {
	repoID        string
	scopeID       string
	generationID  string
	observedAt    time.Time
	repoLocalPath string
	contextJSON   string
}

func scanCanonicalBackendDifferentialRows(t *testing.T, ctx context.Context, db *sql.DB, query string) []canonicalBackendDifferentialRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("query error = %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []canonicalBackendDifferentialRow
	for rows.Next() {
		var r canonicalBackendDifferentialRow
		if err := rows.Scan(&r.repoID, &r.scopeID, &r.generationID, &r.observedAt, &r.repoLocalPath, &r.contextJSON); err != nil {
			t.Fatalf("scan row error = %v", err)
		}
		r.observedAt = r.observedAt.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err() = %v", err)
	}
	return out
}

func openTF11901Schema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("tf11901_canonical_%d", time.Now().UnixNano())
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, defName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_records",
		"fact_records_terraform_backends_active_idx",
		"fact_records_terraform_backends_outer_leg_idx",
	} {
		stmt := strings.ReplaceAll(tfstateMigrationSQL(t, defName), "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ")
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply migration %q: %v", defName, err)
		}
	}
	return sqlDB
}

// TestTerraformBackendCanonicalGenerationConstraintDifferential proves on live
// PostgreSQL that listTerraformBackendCanonicalRowsQuery returns the exact same
// row set as the pre-#11901 query across multi-repo scopes, duplicate
// repository facts, many historical superseded generations, and missing
// repo_local_path, while EXPLAIN (ANALYZE, BUFFERS) confirms zero rescan of
// repo_local_paths and an index scan on (scope_id, generation_id).
func TestTerraformBackendCanonicalGenerationConstraintDifferential(t *testing.T) {
	dsn := os.Getenv(driftJSONBNullDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set; skipping live PG18 differential test", driftJSONBNullDSNEnv)
	}
	ctx := context.Background()
	db := openTF11901Schema(t, ctx, dsn)
	baseTime := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)

	seedScope := func(scopeID, activeGen, sourceKey string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repo_snapshot', 'git', $4, 'git', $4, $2, $2, 'active', $3)
`, scopeID, baseTime, activeGen, sourceKey); err != nil {
			t.Fatalf("insert scope %s: %v", scopeID, err)
		}
	}
	seedGen := func(genID, scopeID, status string, at time.Time) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'commit', $3, $3, $4, $3)
`, genID, scopeID, at, status); err != nil {
			t.Fatalf("insert generation %s: %v", genID, err)
		}
	}
	seedFact := func(factID, scopeID, genID, kind string, at time.Time, payload string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, $1, 'git', $1, $5, $5, $6::jsonb)
`, factID, scopeID, genID, kind, at, payload); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	}

	backendA := string(fixtureBackendFact("s3", "tf11901-bucket", "multi/a.tfstate", "us-east-1"))
	backendB := string(fixtureBackendFact("s3", "tf11901-bucket", "multi/b.tfstate", "us-east-1"))
	backendNoPath := string(fixtureBackendFact("s3", "tf11901-bucket", "nopath/prod.tfstate", "us-east-1"))

	// 1. Multi-repo scope sharing one active (scope_id, generation_id), with
	// duplicate repository facts for repo-alpha (latest-wins) and 40 historical
	// superseded generations carrying stale repository facts.
	seedScope("repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "tf11901-multi")
	seedGen("gen:tf11901-multi:active", "repo_snapshot:tf11901-multi", "active", baseTime)
	seedFact("f:multi:alpha:repo:old", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "repository",
		baseTime.Add(-time.Hour), `{"repo_id":"repo-alpha","local_path":"/repos/alpha-stale"}`)
	seedFact("f:multi:alpha:repo:new", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "repository",
		baseTime, `{"repo_id":"repo-alpha","local_path":"/repos/alpha-live"}`)
	seedFact("f:multi:beta:repo", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "repository",
		baseTime, `{"repo_id":"repo-beta","local_path":"/repos/beta-live"}`)
	seedFact("f:multi:alpha:main", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "file", baseTime,
		fmt.Sprintf(`{"repo_id":"repo-alpha","relative_path":"main.tf","parsed_file_data":{"terraform_backends":%s,"terraform_variables":[],"terraform_locals":[]}}`, backendA))
	seedFact("f:multi:alpha:vars", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "file", baseTime,
		`{"repo_id":"repo-alpha","relative_path":"vars.tf","parsed_file_data":{"terraform_backends":[],"terraform_variables":[{"name":"env"}],"terraform_locals":[]}}`)
	seedFact("f:multi:beta:main", "repo_snapshot:tf11901-multi", "gen:tf11901-multi:active", "file", baseTime,
		fmt.Sprintf(`{"repo_id":"repo-beta","relative_path":"main.tf","parsed_file_data":{"terraform_backends":%s,"terraform_variables":[],"terraform_locals":[]}}`, backendB))

	for i := 1; i <= 40; i++ {
		histGen := fmt.Sprintf("gen:tf11901-multi:hist-%02d", i)
		histAt := baseTime.Add(-time.Duration(i+1) * time.Hour)
		seedGen(histGen, "repo_snapshot:tf11901-multi", "superseded", histAt)
		seedFact(fmt.Sprintf("f:multi:hist-%02d:repo-alpha", i), "repo_snapshot:tf11901-multi", histGen, "repository",
			histAt, fmt.Sprintf(`{"repo_id":"repo-alpha","local_path":"/stale/alpha-%02d"}`, i))
		seedFact(fmt.Sprintf("f:multi:hist-%02d:repo-beta", i), "repo_snapshot:tf11901-multi", histGen, "repository",
			histAt, fmt.Sprintf(`{"repo_id":"repo-beta","local_path":"/stale/beta-%02d"}`, i))
	}

	// 2. Scope whose active generation has NO repository fact (missing
	// repo_local_path), while 20 historical generations DO have repository
	// facts. The missing path must stay empty and never pull a historical path.
	seedScope("repo_snapshot:tf11901-nopath", "gen:tf11901-nopath:active", "tf11901-nopath")
	seedGen("gen:tf11901-nopath:active", "repo_snapshot:tf11901-nopath", "active", baseTime)
	seedFact("f:nopath:main", "repo_snapshot:tf11901-nopath", "gen:tf11901-nopath:active", "file", baseTime,
		fmt.Sprintf(`{"repo_id":"repo-nopath","relative_path":"main.tf","parsed_file_data":{"terraform_backends":%s,"terraform_variables":[],"terraform_locals":[]}}`, backendNoPath))
	seedFact("f:nopath:locals", "repo_snapshot:tf11901-nopath", "gen:tf11901-nopath:active", "file", baseTime,
		`{"repo_id":"repo-nopath","relative_path":"locals.tf","parsed_file_data":{"terraform_backends":[],"terraform_variables":[],"terraform_locals":[{"name":"tag"}]}}`)
	for i := 1; i <= 20; i++ {
		histGen := fmt.Sprintf("gen:tf11901-nopath:hist-%02d", i)
		histAt := baseTime.Add(-time.Duration(i+1) * time.Hour)
		seedGen(histGen, "repo_snapshot:tf11901-nopath", "superseded", histAt)
		seedFact(fmt.Sprintf("f:nopath:hist-%02d:repo", i), "repo_snapshot:tf11901-nopath", histGen, "repository",
			histAt, fmt.Sprintf(`{"repo_id":"repo-nopath","local_path":"/stale/nopath-%02d"}`, i))
	}

	// 3. Decoy files so PostgreSQL plans real index scans instead of seq scans.
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
SELECT 'f:decoy:' || g,
       'repo_snapshot:tf11901-multi', 'gen:tf11901-multi:active', 'file',
       'f:decoy:' || g, 'git', 'f:decoy:' || g, $1, $1,
       '{"repo_id":"repo-alpha","relative_path":"decoy.tf","parsed_file_data":{"terraform_backends":[]}}'::jsonb
FROM generate_series(1, 3000) AS g
`, baseTime); err != nil {
		t.Fatalf("insert decoys: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	wantRows := scanCanonicalBackendDifferentialRows(t, ctx, db, pre11901ListTerraformBackendCanonicalRowsQuery)
	gotRows := scanCanonicalBackendDifferentialRows(t, ctx, db, listTerraformBackendCanonicalRowsQuery)
	if !reflect.DeepEqual(gotRows, wantRows) {
		t.Fatalf("row-set mismatch vs pre-#11901 query:\ngot  (%d): %#v\nwant (%d): %#v", len(gotRows), gotRows, len(wantRows), wantRows)
	}
	if got, want := len(gotRows), 5; got != want {
		t.Fatalf("len(gotRows) = %d, want %d", got, want)
	}

	pathsByRepo := map[string]string{}
	for _, r := range gotRows {
		pathsByRepo[r.repoID] = r.repoLocalPath
	}
	if got := pathsByRepo["repo-alpha"]; got != "/repos/alpha-live" {
		t.Fatalf("repo-alpha repo_local_path = %q, want /repos/alpha-live", got)
	}
	if got := pathsByRepo["repo-beta"]; got != "/repos/beta-live" {
		t.Fatalf("repo-beta repo_local_path = %q, want /repos/beta-live", got)
	}
	if got := pathsByRepo["repo-nopath"]; got != "" {
		t.Fatalf("repo-nopath repo_local_path = %q, want empty string", got)
	}

	// Capture EXPLAIN (ANALYZE, BUFFERS) and verify zero rescan of
	// repo_local_paths, pre-join via backend_with_path, and index scan on
	// (scope_id, generation_id).
	planRows, err := db.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+listTerraformBackendCanonicalRowsQuery)
	if err != nil {
		t.Fatalf("EXPLAIN (ANALYZE, BUFFERS) error = %v", err)
	}
	defer func() { _ = planRows.Close() }()
	var planBuilder strings.Builder
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		planBuilder.WriteString(line)
		planBuilder.WriteByte('\n')
	}
	if err := planRows.Err(); err != nil {
		t.Fatalf("planRows.Err() = %v", err)
	}
	plan := planBuilder.String()
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) listTerraformBackendCanonicalRowsQuery:\n%s", plan)

	if !strings.Contains(plan, "CTE backend_generations") {
		t.Fatalf("plan missing materialized CTE backend_generations:\n%s", plan)
	}
	if !strings.Contains(plan, "CTE repo_local_paths") {
		t.Fatalf("plan missing materialized CTE repo_local_paths:\n%s", plan)
	}
	if !strings.Contains(plan, "CTE backend_with_path") {
		t.Fatalf("plan missing materialized CTE backend_with_path:\n%s", plan)
	}
	repoCTEStart := strings.Index(plan, "CTE repo_local_paths")
	bwpCTEStart := strings.Index(plan, "CTE backend_with_path")
	outerStart := strings.Index(plan, "CTE Scan on backend_with_path")
	if repoCTEStart < 0 || bwpCTEStart <= repoCTEStart || outerStart <= bwpCTEStart {
		t.Fatalf("unexpected CTE ordering in plan:\n%s", plan)
	}
	repoSection := plan[repoCTEStart:bwpCTEStart]
	outerSection := plan[outerStart:]

	// repo_local_paths must evaluate once (loops=1) and return only the 2
	// active-generation repo rows (never the 100 historical repository facts).
	if !regexp.MustCompile(`->\s+Unique\b[^\n]*rows=2(?:\.00)? loops=1`).MatchString(repoSection) {
		t.Fatalf("CTE repo_local_paths did not evaluate once with 2 active-generation rows:\n%s", repoSection)
	}
	if !strings.Contains(repoSection, "Index Scan using fact_records_scope_generation_idx on fact_records repository") {
		t.Fatalf("repo_local_paths missing Index Scan using fact_records_scope_generation_idx on repository:\n%s", repoSection)
	}
	if !strings.Contains(repoSection, "Index Cond: ((scope_id = ") || !strings.Contains(repoSection, "(generation_id = ") {
		t.Fatalf("repo_local_paths missing (scope_id, generation_id) index condition:\n%s", repoSection)
	}
	// Outer arm must read backend_with_path once and never rescan repo_local_paths.
	if !regexp.MustCompile(`CTE Scan on backend_with_path backend[^\n]*loops=1`).MatchString(outerSection) {
		t.Fatalf("outer arm missing single-loop CTE Scan on backend_with_path:\n%s", outerSection)
	}
	if strings.Contains(outerSection, "repo_local_paths") {
		t.Fatalf("outer arm must not rescan repo_local_paths:\n%s", outerSection)
	}
}
