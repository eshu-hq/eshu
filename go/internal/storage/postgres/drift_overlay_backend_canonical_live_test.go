// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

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

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// pre11901ActiveTerraformBackendCanonicalQuery is the exact pre-#11901 overlay
// canonical SQL shape used strictly as the baseline oracle for the live row-set
// equivalence differential below.
const pre11901ActiveTerraformBackendCanonicalQuery = `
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
    backend_fact.scope_id                                     AS scope_id,
    backend_fact.generation_id                                AS generation_id,
    backend_fact.observed_at                                  AS observed_at,
    COALESCE(repo_local_paths.repo_local_path, '')             AS repo_local_path,
    jsonb_build_object(
        'terraform_backends', COALESCE(backend_fact.payload->'parsed_file_data'->'terraform_backends', '[]'::jsonb),
        'terraform_variables', COALESCE(backend_fact.payload->'parsed_file_data'->'terraform_variables', '[]'::jsonb),
        'terraform_locals', COALESCE(backend_fact.payload->'parsed_file_data'->'terraform_locals', '[]'::jsonb)
    )                                                         AS terraform_backend_context,
    backend_fact.fact_id                                      AS fact_id,
    backend_fact.stable_fact_key                              AS stable_fact_key,
    backend_fact.is_tombstone                                 AS is_tombstone,
    backend_fact.payload->>'relative_path'                   AS relative_path
FROM backend_generations AS backend
JOIN fact_records AS backend_fact
  ON backend_fact.scope_id = backend.scope_id
 AND backend_fact.generation_id = backend.generation_id
 AND backend_fact.payload->>'repo_id' = backend.repo_id
LEFT JOIN repo_local_paths
  ON repo_local_paths.scope_id = backend.scope_id
 AND repo_local_paths.generation_id = backend.generation_id
 AND repo_local_paths.repo_id = backend.repo_id
WHERE backend_fact.fact_kind = 'file'
  AND backend_fact.source_system = 'git'
  AND backend_fact.is_tombstone = FALSE
  AND (
      CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_backends')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_variables') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_variables')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_locals') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_locals')
        ELSE 0
      END
  ) > 0
ORDER BY backend.repo_id ASC, backend_fact.scope_id ASC, backend_fact.generation_id ASC, backend_fact.observed_at ASC, backend_fact.fact_id ASC
`

type overlayCanonicalDifferentialRow struct {
	repoID        string
	scopeID       string
	generationID  string
	observedAt    time.Time
	repoLocalPath string
	contextJSON   string
	factID        string
	stableFactKey string
	isTombstone   bool
	relativePath  sql.NullString
}

func scanOverlayCanonicalDifferentialRows(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	query string,
	args ...any,
) []overlayCanonicalDifferentialRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query error = %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []overlayCanonicalDifferentialRow
	for rows.Next() {
		var r overlayCanonicalDifferentialRow
		if err := rows.Scan(
			&r.repoID, &r.scopeID, &r.generationID, &r.observedAt, &r.repoLocalPath,
			&r.contextJSON, &r.factID, &r.stableFactKey, &r.isTombstone, &r.relativePath,
		); err != nil {
			t.Fatalf("scan overlay canonical row: %v", err)
		}
		r.observedAt = r.observedAt.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err() = %v", err)
	}
	return out
}

func openOverlayTF11901Schema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("tf11901_overlay_%d", time.Now().UnixNano())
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
	// Install pg_trgm in public first (like OpenIsolatedSchema): the
	// baseline's own CREATE EXTENSION would land in this isolated schema
	// and vanish on DROP, and a second schema in the same database would
	// then find the extension exists but its operator classes off-path.
	if _, err := sqlDB.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		t.Fatalf("install pg_trgm: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if err := execBaselineForTest(ctx, sqlDB); err != nil {
		t.Fatalf("apply v1 baseline: %v", err)
	}
	return sqlDB
}

func assertOverlayCanonicalPlan(t *testing.T, ctx context.Context, db *sql.DB, label string, wantRepoPathRows int, query string, args ...any) {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s error = %v", label, err)
	}
	defer func() { _ = rows.Close() }()
	var sb strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan %s: %v", label, err)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err() %s: %v", label, err)
	}
	plan := sb.String()
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", label, plan)

	if !strings.Contains(plan, "CTE backend_generations") {
		t.Fatalf("%s: missing materialized CTE backend_generations:\n%s", label, plan)
	}
	repoCTEStart := strings.Index(plan, "CTE repo_local_paths")
	bwpCTEStart := strings.Index(plan, "CTE backend_with_path")
	outerStart := strings.Index(plan, "CTE Scan on backend_with_path")
	if repoCTEStart < 0 || bwpCTEStart <= repoCTEStart || outerStart <= bwpCTEStart {
		t.Fatalf("%s: unexpected CTE ordering in plan:\n%s", label, plan)
	}
	repoSection := plan[repoCTEStart:bwpCTEStart]
	outerSection := plan[outerStart:]

	uniquePattern := regexp.MustCompile(fmt.Sprintf(`->\s+Unique\b[^\n]*rows=%d(?:\.00)? loops=1`, wantRepoPathRows))
	if !uniquePattern.MatchString(repoSection) {
		t.Fatalf("%s: CTE repo_local_paths did not evaluate once with %d target-generation rows:\n%s", label, wantRepoPathRows, repoSection)
	}
	// Partitioned baseline: the scope/generation index scan runs on a
	// fact_records partition leaf, under either the scope/generation child
	// index or the partition's (scope_id, generation_id, fact_kind,
	// observed_at) index, whichever the planner prices cheaper.
	if (!strings.Contains(repoSection, "Index Scan using fact_records_scope_generation_idx") &&
		!strings.Contains(repoSection, "Index Scan using fact_records_code_scope_id_generation_id_fact_kind_observed_idx")) ||
		!strings.Contains(repoSection, " on fact_records") {
		t.Fatalf("%s: repo_local_paths missing scope/generation Index Scan on a fact_records partition:\n%s", label, repoSection)
	}
	if !strings.Contains(repoSection, "Index Cond: ((scope_id = ") || !strings.Contains(repoSection, "(generation_id = ") {
		t.Fatalf("%s: repo_local_paths missing (scope_id, generation_id) index condition:\n%s", label, repoSection)
	}
	if !regexp.MustCompile(`CTE Scan on backend_with_path backend[^\n]*loops=1`).MatchString(outerSection) {
		t.Fatalf("%s: outer arm missing single-loop CTE Scan on backend_with_path:\n%s", label, outerSection)
	}
	if strings.Contains(outerSection, "repo_local_paths") {
		t.Fatalf("%s: outer arm must not rescan repo_local_paths:\n%s", label, outerSection)
	}
}

type canonicalRecordingQueryer struct {
	inner     db.Queryer
	lastQuery string
}

func (r *canonicalRecordingQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	r.lastQuery = query
	return r.inner.QueryContext(ctx, query, args...)
}

// TestDeltaOverlayTerraformBackendCanonicalDifferential proves on live PG18
// that ActiveTerraformBackendCanonicalQuery, its derived base-overlay query,
// and listTerraformBackendCanonicalRowsQuery match pre-#11901 SQL rows and
// EXPLAIN (ANALYZE, BUFFERS) plans (zero repo_local_paths rescan, index scan).
func TestDeltaOverlayTerraformBackendCanonicalDifferential(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping live PG18 overlay differential test")
	}
	ctx := context.Background()
	sqlDB := openOverlayTF11901Schema(t, ctx, dsn)
	baseTime := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)

	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	backendEntry := func(bucket, key string) string {
		return fmt.Sprintf(`{"backend_kind":"s3","bucket":%q,"bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`, bucket, key)
	}

	// 1. Multi-repo active full scope with 30 historical generations.
	exec("multi scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('repository:tf11901-ov-multi', 'repository', 'git', 'tf11901-ov-multi', 'git', 'tf11901-ov-multi', $1, $1, 'active', 'gen-ov-multi-live')`, baseTime)
	exec("multi gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-multi-live', 'repository:tf11901-ov-multi', 'sync', 'commit-multi', $1, $1, $1, 'active')`, baseTime)
	exec("multi repo alpha old", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:multi:alpha:repo:old', 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'repository', 'repo:ov-alpha', 'git', 'repo:ov-alpha:old', $1, $1, '{"repo_id":"ov-alpha","local_path":"/repos/ov-alpha-old"}'::jsonb, fact_domain_family('repository'))`, baseTime.Add(-time.Hour))
	exec("multi repo alpha live", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:multi:alpha:repo:live', 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'repository', 'repo:ov-alpha', 'git', 'repo:ov-alpha:live', $1, $1, '{"repo_id":"ov-alpha","local_path":"/repos/ov-alpha-live"}'::jsonb, fact_domain_family('repository'))`, baseTime)
	exec("multi repo beta live", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:multi:beta:repo:live', 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'repository', 'repo:ov-beta', 'git', 'repo:ov-beta:live', $1, $1, '{"repo_id":"ov-beta","local_path":"/repos/ov-beta-live"}'::jsonb, fact_domain_family('repository'))`, baseTime)
	exec("multi alpha main", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:multi:alpha:main', 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'file', 'file:ov-alpha:main.tf', 'git', 'file:ov-alpha:main.tf', $1, $1, $2::jsonb, fact_domain_family('file'))`,
		baseTime, fmt.Sprintf(`{"repo_id":"ov-alpha","relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_variables":[],"terraform_locals":[]}}`, backendEntry("ov-bucket", "alpha.tfstate")))
	exec("multi beta main", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:multi:beta:main', 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'file', 'file:ov-beta:main.tf', 'git', 'file:ov-beta:main.tf', $1, $1, $2::jsonb, fact_domain_family('file'))`,
		baseTime, fmt.Sprintf(`{"repo_id":"ov-beta","relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_variables":[],"terraform_locals":[]}}`, backendEntry("ov-bucket", "beta.tfstate")))
	for i := 1; i <= 30; i++ {
		histGen := fmt.Sprintf("gen-ov-multi-hist-%02d", i)
		histAt := baseTime.Add(-time.Duration(i+1) * time.Hour)
		exec("multi hist gen", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ($1, 'repository:tf11901-ov-multi', 'sync', $2, $3, $3, $3, 'superseded')`, histGen, "commit-hist-"+histGen, histAt)
		exec("multi hist repo", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, 'repository:tf11901-ov-multi', $2, 'repository', $1, 'git', $1, $3, $3, $4::jsonb, fact_domain_family('repository'))`,
			"ov:multi:hist:"+histGen, histGen, histAt, fmt.Sprintf(`{"repo_id":"ov-alpha","local_path":"/stale/%s"}`, histGen))
	}

	// 2. Delta-active scope whose backend lives in its superseded base full
	// generation, with 25 older historical generations carrying stale repository
	// facts.
	exec("delta scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('repository:tf11901-ov-delta', 'repository', 'git', 'tf11901-ov-delta', 'git', 'tf11901-ov-delta', $1, $1, 'active', 'gen-ov-delta-live')`, baseTime)
	exec("delta base gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-delta-base', 'repository:tf11901-ov-delta', 'sync', false, 'commit-ov-delta-base', $1, $1, $1, 'superseded')`, baseTime.Add(-time.Hour))
	exec("delta active gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-delta-live', 'repository:tf11901-ov-delta', 'sync', true, 'commit-ov-delta-live', 'commit-ov-delta-base', 'commit-ov-delta-base', $1, $1, $1, 'active')`, baseTime)
	exec("delta base repo", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:delta:base:repo', 'repository:tf11901-ov-delta', 'gen-ov-delta-base', 'repository', 'repo:ov-delta', 'git', 'repo:ov-delta', $1, $1, '{"repo_id":"ov-delta","local_path":"/repos/ov-delta-base"}'::jsonb, fact_domain_family('repository'))`, baseTime.Add(-time.Hour))
	exec("delta base backend", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:delta:base:backend', 'repository:tf11901-ov-delta', 'gen-ov-delta-base', 'file', 'file:ov-delta:backend.tf', 'git', 'file:ov-delta:backend.tf', $1, $1, $2::jsonb, fact_domain_family('file'))`,
		baseTime.Add(-time.Hour), fmt.Sprintf(`{"repo_id":"ov-delta","relative_path":"backend.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_variables":[],"terraform_locals":[]}}`, backendEntry("ov-bucket", "delta.tfstate")))
	exec("delta live repo", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:delta:live:repo', 'repository:tf11901-ov-delta', 'gen-ov-delta-live', 'repository', 'repo:ov-delta', 'git', 'repo:ov-delta', $1, $1, '{"repo_id":"ov-delta","local_path":"/repos/ov-delta-live","delta_generation":true,"delta_relative_paths":["outputs.tf"],"delta_deleted_relative_paths":[]}'::jsonb, fact_domain_family('repository'))`, baseTime)
	for i := 1; i <= 25; i++ {
		histGen := fmt.Sprintf("gen-ov-delta-hist-%02d", i)
		histAt := baseTime.Add(-time.Duration(i+2) * time.Hour)
		exec("delta hist gen", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ($1, 'repository:tf11901-ov-delta', 'sync', false, $2, $3, $3, $3, 'superseded')`, histGen, "commit-"+histGen, histAt)
		exec("delta hist repo", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, 'repository:tf11901-ov-delta', $2, 'repository', $1, 'git', $1, $3, $3, $4::jsonb, fact_domain_family('repository'))`,
			"ov:delta:hist:"+histGen, histGen, histAt, fmt.Sprintf(`{"repo_id":"ov-delta","local_path":"/stale/%s"}`, histGen))
	}

	// 3. Delta-active scope with MISSING repo_local_path on the base generation.
	exec("delta nopath scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('repository:tf11901-ov-nopath', 'repository', 'git', 'tf11901-ov-nopath', 'git', 'tf11901-ov-nopath', $1, $1, 'active', 'gen-ov-nopath-live')`, baseTime)
	exec("delta nopath base gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-nopath-base', 'repository:tf11901-ov-nopath', 'sync', false, 'commit-ov-nopath-base', $1, $1, $1, 'superseded')`, baseTime.Add(-time.Hour))
	exec("delta nopath active gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-nopath-live', 'repository:tf11901-ov-nopath', 'sync', true, 'commit-ov-nopath-live', 'commit-ov-nopath-base', 'commit-ov-nopath-base', $1, $1, $1, 'active')`, baseTime)
	exec("delta nopath base backend", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:nopath:base:backend', 'repository:tf11901-ov-nopath', 'gen-ov-nopath-base', 'file', 'file:ov-nopath:backend.tf', 'git', 'file:ov-nopath:backend.tf', $1, $1, $2::jsonb, fact_domain_family('file'))`,
		baseTime.Add(-time.Hour), fmt.Sprintf(`{"repo_id":"ov-nopath","relative_path":"backend.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_variables":[],"terraform_locals":[]}}`, backendEntry("ov-bucket", "nopath.tfstate")))

	// 4. Decoy files so PostgreSQL chooses real index scans.
	exec("decoys", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'ov:decoy:' || g, 'repository:tf11901-ov-multi', 'gen-ov-multi-live', 'file',
       'ov:decoy:' || g, 'git', 'ov:decoy:' || g, $1, $1,
       '{"repo_id":"ov-alpha","relative_path":"decoy.tf","parsed_file_data":{"terraform_backends":[]}}'::jsonb, fact_domain_family('file')
FROM generate_series(1, 3000) AS g`, baseTime)
	exec("analyze", `ANALYZE ingestion_scopes, scope_generations, fact_records`)

	// Active leg row-set equivalence differential.
	wantActive := scanOverlayCanonicalDifferentialRows(t, ctx, sqlDB, pre11901ActiveTerraformBackendCanonicalQuery)
	gotActive := scanOverlayCanonicalDifferentialRows(t, ctx, sqlDB, tfstate.ActiveTerraformBackendCanonicalQuery)
	if !reflect.DeepEqual(gotActive, wantActive) {
		t.Fatalf("active leg row-set mismatch:\ngot  (%d): %#v\nwant (%d): %#v", len(gotActive), gotActive, len(wantActive), wantActive)
	}
	if len(gotActive) != 2 {
		t.Fatalf("len(gotActive) = %d, want 2", len(gotActive))
	}
	activePaths := map[string]string{}
	for _, r := range gotActive {
		activePaths[r.repoID] = r.repoLocalPath
	}
	if got := activePaths["ov-alpha"]; got != "/repos/ov-alpha-live" {
		t.Fatalf("ov-alpha repo_local_path = %q, want /repos/ov-alpha-live", got)
	}
	if got := activePaths["ov-beta"]; got != "/repos/ov-beta-live" {
		t.Fatalf("ov-beta repo_local_path = %q, want /repos/ov-beta-live", got)
	}

	// Derived base-overlay leg row-set equivalence differential.
	wantBaseSQL, err := deriveDeltaOverlayBaseQuery(pre11901ActiveTerraformBackendCanonicalQuery, 1)
	if err != nil {
		t.Fatalf("derive pre-11901 base SQL: %v", err)
	}
	gotBaseSQL, err := deriveDeltaOverlayBaseQuery(tfstate.ActiveTerraformBackendCanonicalQuery, 1)
	if err != nil {
		t.Fatalf("derive shipped base SQL: %v", err)
	}
	baseGens := []string{"gen-ov-delta-base", "gen-ov-nopath-base"}
	wantBase := scanOverlayCanonicalDifferentialRows(t, ctx, sqlDB, wantBaseSQL, baseGens)
	gotBase := scanOverlayCanonicalDifferentialRows(t, ctx, sqlDB, gotBaseSQL, baseGens)
	if !reflect.DeepEqual(gotBase, wantBase) {
		t.Fatalf("base leg row-set mismatch:\ngot  (%d): %#v\nwant (%d): %#v", len(gotBase), gotBase, len(wantBase), wantBase)
	}
	if len(gotBase) != 2 {
		t.Fatalf("len(gotBase) = %d, want 2", len(gotBase))
	}
	basePaths := map[string]string{}
	for _, r := range gotBase {
		basePaths[r.repoID] = r.repoLocalPath
	}
	if got := basePaths["ov-delta"]; got != "/repos/ov-delta-base" {
		t.Fatalf("ov-delta base repo_local_path = %q, want /repos/ov-delta-base", got)
	}
	if got := basePaths["ov-nopath"]; got != "" {
		t.Fatalf("ov-nopath base repo_local_path = %q, want empty string", got)
	}

	// End-to-end overlay resolution for the delta-active scope.
	overlay := TerraformDriftOverlay{Store: NewFactStore(SQLDB{DB: sqlDB})}
	deltaHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://ov-bucket/delta.tfstate")
	resolved, err := overlay.ListTerraformBackendsByLocator(ctx, "s3", deltaHash)
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator(delta) error = %v", err)
	}
	if len(resolved) != 1 || resolved[0].RepoID != "ov-delta" || resolved[0].CommitID != "gen-ov-delta-live" {
		t.Fatalf("resolved delta backend = %#v, want single row (ov-delta, gen-ov-delta-live)", resolved)
	}

	assertOverlayCanonicalPlan(t, ctx, sqlDB, "ActiveTerraformBackendCanonicalQuery", 2, tfstate.ActiveTerraformBackendCanonicalQuery)
	assertOverlayCanonicalPlan(t, ctx, sqlDB, "DerivedBaseTerraformBackendCanonicalQuery", 1, gotBaseSQL, baseGens)

	t.Run("listTerraformBackendCanonicalRowsQuery", func(t *testing.T) {
		rec := &canonicalRecordingQueryer{inner: SQLDB{DB: sqlDB}}
		alphaHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://ov-bucket/alpha.tfstate")
		got, err := (tfstate.PostgresTerraformBackendQuery{DB: rec}).ListTerraformBackendsByLocator(ctx, "s3", alphaHash)
		if err != nil {
			t.Fatalf("ListTerraformBackendsByLocator(alpha) error = %v", err)
		}
		if len(got) != 1 || got[0].RepoID != "ov-alpha" || got[0].CommitID != "gen-ov-multi-live" {
			t.Fatalf("canonical backend = %#v, want (ov-alpha, gen-ov-multi-live)", got)
		}
		rows, err := sqlDB.QueryContext(ctx, rec.lastQuery)
		if err != nil {
			t.Fatalf("query listTerraformBackendCanonicalRowsQuery: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var idx int
		for rows.Next() {
			var r overlayCanonicalDifferentialRow
			if err := rows.Scan(&r.repoID, &r.scopeID, &r.generationID, &r.observedAt, &r.repoLocalPath, &r.contextJSON); err != nil {
				t.Fatalf("scan canonical row: %v", err)
			}
			r.observedAt = r.observedAt.UTC()
			if idx >= len(wantActive) {
				t.Fatalf("extra canonical row %d: %#v", idx, r)
			}
			w := wantActive[idx]
			w.factID, w.stableFactKey, w.isTombstone, w.relativePath = "", "", false, sql.NullString{}
			if !reflect.DeepEqual(r, w) {
				t.Fatalf("canonical row %d mismatch:\ngot  %#v\nwant %#v", idx, r, w)
			}
			idx++
		}
		if err := rows.Err(); err != nil || idx != len(wantActive) {
			t.Fatalf("canonical rows err=%v count=%d want=%d", err, idx, len(wantActive))
		}
		assertOverlayCanonicalPlan(t, ctx, sqlDB, "listTerraformBackendCanonicalRowsQuery", 2, rec.lastQuery)
	})

	t.Run("var_inputs_content_tfvars", runTerraformDriftOverlayVarInputsLiveContentTfvars)
}

// runTerraformDriftOverlayVarInputsLiveContentTfvars proves against real
// Postgres that TerraformDriftOverlay resolves an interpolated S3 backend
// bucket from a fact_kind='content' *.tfvars fact through
// ActiveBackendVarInputFilesForOverlayQuery, via both
// ListTerraformBackendsByLocators and ListTerraformBackendsByStateKeys.
func runTerraformDriftOverlayVarInputsLiveContentTfvars(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping live PG18 overlay var-inputs test")
	}
	ctx := context.Background()
	sqlDB := openOverlayTF11901Schema(t, ctx, dsn)
	baseTime := time.Date(2026, time.December, 8, 11, 0, 0, 0, time.UTC)
	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("varlive scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('repository:ov-varlive', 'repository', 'git', 'ov-varlive', 'git', 'ov-varlive', $1, $1, 'active', 'gen-ov-varlive')`, baseTime)
	exec("varlive gen", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status)
VALUES ('gen-ov-varlive', 'repository:ov-varlive', 'sync', 'commit-varlive', $1, $1, $1, 'active')`, baseTime)
	exec("varlive repo", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:varlive:repo', 'repository:ov-varlive', 'gen-ov-varlive', 'repository', 'repo:ov-varlive', 'git', 'repo:ov-varlive', $1, $1, '{"repo_id":"ov-varlive","local_path":"/repos/ov-varlive"}'::jsonb, fact_domain_family('repository'))`, baseTime)
	exec("varlive backend", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:varlive:backend', 'repository:ov-varlive', 'gen-ov-varlive', 'file', 'file:ov-varlive:backend.tf', 'git', 'file:ov-varlive:backend.tf', $1, $1, $2::jsonb, fact_domain_family('file'))`,
		baseTime, `{"repo_id":"ov-varlive","relative_path":"backend.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.aws_profile}-terraform-state","bucket_is_literal":false,"key":"net/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"backend.tf","line_number":2,"uid":"tb-ov-varlive"}],"terraform_variables":[],"terraform_locals":[]}}`)
	exec("varlive content tfvars", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('ov:varlive:tfvars', 'repository:ov-varlive', 'gen-ov-varlive', 'content', 'content:ov-varlive:envs/qa.tfvars', 'git', 'content:ov-varlive:envs/qa.tfvars', $1, $1, $2::jsonb, fact_domain_family('content'))`,
		baseTime, fmt.Sprintf(`{"repo_id":"ov-varlive","content_path":"envs/qa.tfvars","content_body":%q}`, "REDACTED_secret_literal\naws_profile = \"acme-qa\"\naccount_id = \"111122223333\"\n"))
	exec("analyze varlive", `ANALYZE ingestion_scopes, scope_generations, fact_records`)

	overlay := TerraformDriftOverlay{Store: NewFactStore(SQLDB{DB: sqlDB})}
	stateKey := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "net/terraform.tfstate"}
	ownersByKey, err := overlay.ListTerraformBackendsByStateKeys(ctx, []tfstatebackend.BackendStateKey{stateKey})
	if err != nil {
		t.Fatalf("overlay ListTerraformBackendsByStateKeys() live error = %v", err)
	}
	owners := ownersByKey[stateKey]
	if len(owners) != 1 || owners[0].Bucket != "acme-qa-terraform-state" || !owners[0].BucketExact || owners[0].Row.RepoID != "ov-varlive" {
		t.Fatalf("overlay live state-key owners = %+v, want single acme-qa exact ov-varlive owner", owners)
	}
	if strings.Contains(owners[0].Bucket, "REDACTED") || owners[0].Environment != "qa" || owners[0].Account != "111122223333" {
		t.Fatalf("overlay live owner context = %+v, want qa/111122223333 without REDACTED leak", owners[0])
	}

	hash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://acme-qa-terraform-state/net/terraform.tfstate")
	key := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: hash}
	byLocator, err := overlay.ListTerraformBackendsByLocators(ctx, []tfstatebackend.BackendLocatorKey{key})
	if err != nil {
		t.Fatalf("overlay ListTerraformBackendsByLocators() live error = %v", err)
	}
	if rows := byLocator[key]; len(rows) != 1 || rows[0].RepoID != "ov-varlive" || rows[0].CommitID != "gen-ov-varlive" {
		t.Fatalf("overlay live locator rows = %+v, want single (ov-varlive, gen-ov-varlive) row", byLocator[key])
	}
}
