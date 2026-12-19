// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func openBackendFilter12902LiveSchema(t *testing.T, ctx context.Context) *sql.DB {
	t.Helper()
	var dsn string
	for _, envVar := range []string{"ESHU_POSTGRES_DSN", "ESHU_TEST_POSTGRES_DSN"} {
		if value := strings.TrimSpace(os.Getenv(envVar)); value != "" {
			dsn = value
			break
		}
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN or ESHU_TEST_POSTGRES_DSN to run live tfstate filter scope proof")
	}

	schemaName := fmt.Sprintf("tfstate_backend_filter_12902_%d", time.Now().UnixNano())
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema %s: %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, migrationName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_records",
		"fact_records_domain_family_additive",
		"fact_records_terraform_backends_active_idx",
		"fact_records_terraform_backends_outer_leg_idx",
	} {
		if _, err := sqlDB.ExecContext(ctx, tfstateMigrationSQL(t, migrationName)); err != nil {
			t.Fatalf("apply migration %q: %v", migrationName, err)
		}
	}
	return sqlDB
}

func explainText(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN error = %v, want nil", err)
	}
	defer func() { _ = rows.Close() }()

	var out strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN row error = %v, want nil", err)
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows.Err() = %v, want nil", err)
	}
	return out.String()
}

// TestBackendFilterQueriesScopeToGitCollectorKindLive proves #12902 against
// real PostgreSQL:
//  1. Filtered and repo-scoped Terraform, Terragrunt, local-candidate, and
//     git-readiness queries ignore active non-git scopes even when those scopes
//     carry source_system = 'git' facts.
//  2. Terragrunt file facts without top-level artifact_type still match, while
//     empty arrays and hostile null/scalar payloads survive without SQLSTATE
//     22023.
//  3. EXPLAIN (ANALYZE, BUFFERS) plans filter collector_kind = 'git' and
//     materialize matching_backend_generations on the backend filter query.
func TestBackendFilterQueriesScopeToGitCollectorKindLive(t *testing.T) {
	ctx := context.Background()
	sqlDB := openBackendFilter12902LiveSchema(t, ctx)
	now := time.Date(2026, time.December, 16, 11, 0, 0, 0, time.UTC)

	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}

	// Seed active git scope + generation.
	exec("seed git scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ('repo_snapshot:git-infra', 'repository', 'git', 'repo-git-infra', 'git', 'repo-git-infra', $1, $1, 'active', 'gen-git-1')`, now)
	exec("seed git generation", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ('gen-git-1', 'repo_snapshot:git-infra', 'poll', $1, $1, 'active', $1)`, now)

	// Seed a non-git active scope that also holds a decoy source_system='git'
	// fact matching the same bucket/repo pattern; it must be excluded by
	// scope.collector_kind = 'git'.
	exec("seed non-git decoy scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
VALUES ('vuln_scope:decoy', 'vulnerability_intelligence', 'git', 'repo-nongit-decoy', 'vulnerability_intelligence', 'decoy', $1, $1, 'active', 'gen-nongit-1')`, now)
	exec("seed non-git decoy generation", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ('gen-nongit-1', 'vuln_scope:decoy', 'poll', $1, $1, 'active', $1)`, now)

	// Seed bulk non-git active scopes so planner statistics reflect realistic
	// collector_kind skew.
	exec("seed bulk non-git scopes", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
     observed_at, ingested_at, status, active_generation_id)
SELECT 'vuln_scope:bulk-' || g, 'vulnerability_intelligence', 'vulnerability_intelligence',
       'cve-' || g, 'vulnerability_intelligence', 'p0', $1, $1, 'active', 'gen-bulk-' || g
FROM generate_series(1, 500) AS g`, now)
	exec("seed bulk non-git generations", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT 'gen-bulk-' || g, 'vuln_scope:bulk-' || g, 'poll', $1, $1, 'active', $1
FROM generate_series(1, 500) AS g`, now)

	insertFact := func(factID, scopeID, genID, factKind, payload string) {
		t.Helper()
		exec("insert "+factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, $1, 'git', $1, $5, $5, $6::jsonb)`,
			factID, scopeID, genID, factKind, now, payload)
	}

	// Git scope facts: repository, terraform backend, terragrunt remote_state
	// (deliberately without top-level artifact_type, matching FileFactEnvelope),
	// empty/null/scalar terragrunt payloads, and a local state candidate.
	insertFact("fact:git:repo", "repo_snapshot:git-infra", "gen-git-1", "repository",
		`{"repo_id":"repo-git-infra","local_path":"/repos/repo-git-infra"}`)
	insertFact("fact:git:backend", "repo_snapshot:git-infra", "gen-git-1", "file", `{
		"repo_id":"repo-git-infra",
		"relative_path":"infra/backend.tf",
		"parsed_file_data":{
			"terraform_backends":[{
				"backend_kind":"s3",
				"bucket":"tfstate-12902",
				"bucket_is_literal":true,
				"key":"prod/app/terraform.tfstate",
				"key_is_literal":true,
				"region":"us-east-1",
				"region_is_literal":true
			}],
			"terraform_variables":[],
			"terraform_locals":[],
			"terragrunt_remote_states":[]
		}
	}`)
	insertFact("fact:git:terragrunt", "repo_snapshot:git-infra", "gen-git-1", "file", `{
		"repo_id":"repo-git-infra",
		"relative_path":"live/prod/terragrunt.hcl",
		"parsed_file_data":{
			"terraform_backends":[],
			"terragrunt_remote_states":[{
				"backend_kind":"s3",
				"bucket":"tfstate-12902",
				"bucket_is_literal":true,
				"key":"prod/tg/terraform.tfstate",
				"key_is_literal":true,
				"region":"us-east-1",
				"region_is_literal":true,
				"resolved_from":"include_chain"
			}]
		}
	}`)
	insertFact("fact:git:tg-null", "repo_snapshot:git-infra", "gen-git-1", "file", `{
		"repo_id":"repo-git-infra",
		"relative_path":"live/null/terragrunt.hcl",
		"parsed_file_data":{"terragrunt_remote_states":null}
	}`)
	insertFact("fact:git:tg-scalar", "repo_snapshot:git-infra", "gen-git-1", "file", `{
		"repo_id":"repo-git-infra",
		"relative_path":"live/scalar/terragrunt.hcl",
		"parsed_file_data":{"terragrunt_remote_states":"not-an-array"}
	}`)
	insertFact("fact:git:local", "repo_snapshot:git-infra", "gen-git-1", "terraform_state_candidate", `{
		"repo_id":"repo-git-infra",
		"relative_path":"env/local/terraform.tfstate"
	}`)

	// Decoy non-git scope facts with source_system='git': must never surface.
	insertFact("fact:nongit:repo", "vuln_scope:decoy", "gen-nongit-1", "repository",
		`{"repo_id":"repo-nongit-decoy","local_path":"/repos/repo-nongit-decoy"}`)
	insertFact("fact:nongit:backend", "vuln_scope:decoy", "gen-nongit-1", "file", `{
		"repo_id":"repo-nongit-decoy",
		"relative_path":"decoy/backend.tf",
		"parsed_file_data":{
			"terraform_backends":[{
				"backend_kind":"s3",
				"bucket":"tfstate-12902",
				"bucket_is_literal":true,
				"key":"decoy/app/terraform.tfstate",
				"key_is_literal":true,
				"region":"us-east-1",
				"region_is_literal":true
			}]
		}
	}`)
	insertFact("fact:nongit:terragrunt", "vuln_scope:decoy", "gen-nongit-1", "file", `{
		"repo_id":"repo-nongit-decoy",
		"relative_path":"decoy/terragrunt.hcl",
		"parsed_file_data":{
			"terragrunt_remote_states":[{
				"backend_kind":"s3",
				"bucket":"tfstate-12902",
				"bucket_is_literal":true,
				"key":"decoy/tg/terraform.tfstate",
				"key_is_literal":true,
				"region":"us-east-1",
				"region_is_literal":true
			}]
		}
	}`)

	exec("analyze tables", `ANALYZE ingestion_scopes, scope_generations, fact_records`)

	reader := TerraformStateBackendFactReader{DB: tfstateSQLDB{db: sqlDB}}
	filter := terraformstate.DiscoveryBackendFilter{
		TargetScopeID: "aws-prod",
		BackendKind:   terraformstate.BackendS3,
		Bucket:        "tfstate-12902",
		Region:        "us-east-1",
	}

	// 1. Filtered discovery (both backend + terragrunt filter queries).
	filtered, err := reader.TerraformStateCandidates(ctx, terraformstate.DiscoveryQuery{
		BackendFilters: []terraformstate.DiscoveryBackendFilter{filter},
	})
	if err != nil {
		t.Fatalf("filtered TerraformStateCandidates() error = %v, want nil", err)
	}
	gotLocators := make(map[string]struct{}, len(filtered))
	for _, candidate := range filtered {
		gotLocators[candidate.State.Locator] = struct{}{}
	}
	wantLocators := map[string]struct{}{
		"s3://tfstate-12902/prod/app/terraform.tfstate": {},
		"s3://tfstate-12902/prod/tg/terraform.tfstate":  {},
	}
	if len(gotLocators) != len(wantLocators) {
		t.Fatalf("filtered locators = %v, want %v (non-git decoy scope must be excluded)", gotLocators, wantLocators)
	}
	for locator := range wantLocators {
		if _, ok := gotLocators[locator]; !ok {
			t.Fatalf("filtered locators %v missing %q", gotLocators, locator)
		}
	}

	// 2. Repo-scoped discovery + local candidate query.
	repoCandidates, err := reader.TerraformStateCandidates(ctx, terraformstate.DiscoveryQuery{
		RepoIDs:                     []string{"repo-git-infra", "repo-nongit-decoy"},
		IncludeLocalStateCandidates: true,
		ApprovedLocalCandidates: []terraformstate.LocalStateCandidateRef{{
			RepoID:        "repo-git-infra",
			RelativePath:  "env/local/terraform.tfstate",
			TargetScopeID: "aws-prod",
		}},
	})
	if err != nil {
		t.Fatalf("repo-scoped TerraformStateCandidates() error = %v, want nil", err)
	}
	if got, want := len(repoCandidates), 3; got != want {
		t.Fatalf("repo-scoped candidates = %d (%#v), want %d (backend + terragrunt + local from git scope only)", got, repoCandidates, want)
	}

	// 2b. Overlay twin ActiveTerraformBackendFactsQuery matches the same git-only scope boundary.
	var overlayDecoyCount int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT count(*) FROM (`+ActiveTerraformBackendFactsQuery+`) AS overlay_rows`,
		array.StringArray([]string{"repo-nongit-decoy"}),
	).Scan(&overlayDecoyCount); err != nil {
		t.Fatalf("ActiveTerraformBackendFactsQuery(repo-nongit-decoy) error = %v", err)
	}
	if overlayDecoyCount != 0 {
		t.Fatalf("ActiveTerraformBackendFactsQuery(repo-nongit-decoy) rows = %d, want 0", overlayDecoyCount)
	}
	var overlayGitCount int
	if err := sqlDB.QueryRowContext(
		ctx,
		`SELECT count(*) FROM (`+ActiveTerraformBackendFactsQuery+`) AS overlay_rows`,
		array.StringArray([]string{"repo-git-infra"}),
	).Scan(&overlayGitCount); err != nil {
		t.Fatalf("ActiveTerraformBackendFactsQuery(repo-git-infra) error = %v", err)
	}
	if overlayGitCount != 1 {
		t.Fatalf("ActiveTerraformBackendFactsQuery(repo-git-infra) rows = %d, want 1", overlayGitCount)
	}

	// 3. Git readiness ignores non-git scopes.
	readiness := TerraformStateGitReadinessChecker{DB: tfstateSQLDB{db: sqlDB}}
	gitReady, err := readiness.GitGenerationCommitted(ctx, "repo-git-infra")
	if err != nil || !gitReady {
		t.Fatalf("GitGenerationCommitted(repo-git-infra) = (%v, %v), want (true, nil)", gitReady, err)
	}
	nonGitReady, err := readiness.GitGenerationCommitted(ctx, "repo-nongit-decoy")
	if err != nil || nonGitReady {
		t.Fatalf("GitGenerationCommitted(repo-nongit-decoy) = (%v, %v), want (false, nil)", nonGitReady, err)
	}

	// 4. EXPLAIN plans filter collector_kind = 'git' and materialize matching_backend_generations.
	filterJSON, err := terraformStateBackendFiltersJSON([]terraformstate.DiscoveryBackendFilter{filter})
	if err != nil {
		t.Fatalf("terraformStateBackendFiltersJSON() error = %v", err)
	}
	backendPlan := explainText(t, ctx, sqlDB, listTerraformBackendFactsByFilterQuery, filterJSON)
	for _, want := range []string{
		"collector_kind = 'git'",
		"CTE Scan on matching_backend_generations",
	} {
		if !strings.Contains(backendPlan, want) {
			t.Fatalf("backend filter EXPLAIN missing %q:\n%s", want, backendPlan)
		}
	}
	terragruntPlan := explainText(t, ctx, sqlDB, listTerragruntRemoteStateFactsByFilterQuery, filterJSON)
	if !strings.Contains(terragruntPlan, "collector_kind = 'git'") {
		t.Fatalf("terragrunt filter EXPLAIN missing collector_kind = 'git':\n%s", terragruntPlan)
	}
}
