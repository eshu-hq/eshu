// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/cicd"
)

// seedCoverageWarnings adds ci.warning facts on top of seedPlanRows: one
// counted deployment_permission_denied on scope-plan-7's active generation,
// plus a tombstone, an unrelated reason, and a superseded-generation warning
// that must never count, and 4000 unrelated active warnings across every scope
// so the fact partition is populated when the planner chooses its path.
func seedCoverageWarnings(ctx context.Context, t *testing.T, db *sql.DB, observed time.Time) {
	t.Helper()
	mustExecLive(ctx, t, db, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ('gen-old-scope-plan-7', 'scope-plan-7', 'sync', $1, $1, $1, 'superseded', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`, observed.Add(-time.Hour))
	insert := `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'ci.warning', 'kubernetes_runtime', $1, 'ci_cd_run', $1, $4, $4, $5, jsonb_build_object('provider', 'github_actions', 'reason', $6::text, 'message', $7::text, 'partial_generation', true))`
	for _, row := range []struct {
		id, scope, generation, reason, message string
		tombstone                              bool
	}{
		{"w-denied", "scope-plan-7", "gen-scope-plan-7", "deployment_permission_denied", "deployments read returned 403 Forbidden", false},
		{"w-tombstone", "scope-plan-7", "gen-scope-plan-7", "deployment_permission_denied", "retracted", true},
		{"w-unrelated", "scope-plan-7", "gen-scope-plan-7", "partial_jobs_payload", "job metadata was partial", false},
		{"w-superseded", "scope-plan-7", "gen-old-scope-plan-7", "deployments_truncated", "older generation", false},
	} {
		mustExecLive(ctx, t, db, insert, row.id, row.scope, row.generation, observed, row.tombstone, row.reason, row.message)
	}
	mustExecLive(ctx, t, db, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'w-noise-' || g, 'scope-plan-' || (g % 40), 'gen-scope-plan-' || (g % 40), 'ci.warning', 'kubernetes_runtime',
  'w-noise-' || g, 'ci_cd_run', 'w-noise-' || g, $1, $1, FALSE,
  jsonb_build_object('provider', 'github_actions', 'reason', 'partial_artifacts_payload', 'message', 'noise')
FROM generate_series(1, 4000) AS g`, observed)
	mustExecLive(ctx, t, db, `ANALYZE fact_records`)
}

// TestCICDDeploymentCoverageLive proves the empty-deployments coverage probe
// (#12974) on live PostgreSQL: it finds the anchor's run scopes, reports only
// active, non-tombstoned deployment-coverage warnings on those scopes' active
// generations, honors the caller grant, and plans without a sequential scan.
func TestCICDDeploymentCoverageLive(t *testing.T) {
	ctx, db, _ := openReadModelProofDB(t)
	seedPlanRows(ctx, t, db)
	observed := time.Date(2026, 12, 17, 23, 0, 0, 0, time.UTC)
	seedCoverageWarnings(ctx, t, db, observed)
	store := cicd.NewPostgresReadModelStoreWithReadStore(liveSQLReadStore{db: db})
	all := cicd.ReadModelGrant{AllScopes: true}

	// repository:r_7 runs are seeded on scope-plan-7 and scope-plan-27
	// (g % 500 = 7 implies g % 40 is 7 or 27).
	for _, tc := range []struct {
		label        string
		filter       cicd.DeploymentCoverageFilter
		wantRuns     bool
		wantWarnings []string
	}{
		{"repository all scopes", cicd.DeploymentCoverageFilter{RepositoryID: "repository:r_7", Grant: all}, true, []string{"scope-plan-7/deployment_permission_denied"}},
		{"repository grant excludes warning scope", cicd.DeploymentCoverageFilter{RepositoryID: "repository:r_7", Grant: cicd.ReadModelGrant{AllowedScopeIDs: []string{"scope-plan-27"}}}, true, nil},
		{"scope anchor", cicd.DeploymentCoverageFilter{ScopeID: "scope-plan-7", Grant: all}, true, []string{"scope-plan-7/deployment_permission_denied"}},
		{"repository without runs", cicd.DeploymentCoverageFilter{RepositoryID: "repository:r_missing", Grant: all}, false, nil},
	} {
		coverage, err := store.DeploymentCoverage(ctx, tc.filter)
		if err != nil {
			t.Fatalf("%s: DeploymentCoverage() error = %v", tc.label, err)
		}
		var got []string
		for _, warning := range coverage.Warnings {
			got = append(got, warning.ScopeID+"/"+warning.Reason)
			if !warning.ObservedAt.Equal(observed) || warning.Message == "" {
				t.Fatalf("%s: warning = %+v, want observed_at %s and a message", tc.label, warning, observed)
			}
		}
		if coverage.WorkflowRunsObserved != tc.wantRuns || !slices.Equal(got, tc.wantWarnings) {
			t.Fatalf("%s: coverage = runs %v warnings %v, want runs %v warnings %v", tc.label, coverage.WorkflowRunsObserved, got, tc.wantRuns, tc.wantWarnings)
		}
	}

	for _, filter := range []cicd.DeploymentCoverageFilter{
		{RepositoryID: "repository:r_7", Grant: all},
		{ScopeID: "scope-plan-7", Grant: all},
	} {
		query, args := cicd.BuildDeploymentCoverageQuery(filter)
		indexes, _, _ := explainPlanStats(ctx, t, db, "cicd deployment coverage "+filter.RepositoryID+filter.ScopeID, query, args...)
		// ingestion_scopes holds one row per collector scope; a sequential
		// scan of it is the planner's correct choice at that size. The run
		// read model and the fact partition must be index-anchored.
		for _, relation := range seqScannedRelations(ctx, t, db, query, args...) {
			if relation != "ingestion_scopes" {
				t.Fatalf("deployment coverage %+v sequentially scans %s (indexes %v)", filter, relation, indexes)
			}
		}
		if filter.RepositoryID != "" && !slices.Contains(indexes, "cicd_runs_current_repository_idx") {
			t.Fatalf("deployment coverage repository anchor indexes = %v, want cicd_runs_current_repository_idx", indexes)
		}
	}
}

// seqScannedRelations returns the relation of every Seq Scan node in the
// query's EXPLAIN plan.
func seqScannedRelations(ctx context.Context, t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	var doc []map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
		t.Fatalf("decode EXPLAIN JSON: %v", err)
	}
	var relations []string
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" {
			relation, _ := node["Relation Name"].(string)
			relations = append(relations, relation)
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if m, ok := child.(map[string]any); ok {
				walk(m)
			}
		}
	}
	plan, _ := doc[0]["Plan"].(map[string]any)
	walk(plan)
	return relations
}
