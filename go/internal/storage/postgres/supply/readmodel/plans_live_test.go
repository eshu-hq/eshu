// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// planScopes is the number of scopes the plan seed spreads rows across.
const planScopes = 40

// sha256Hex mirrors the seed SQL's encode(sha256(convert_to(s, 'UTF8')),
// 'hex') so probes hit seeded values.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// planReadModelTables are the migration 497 tables whose indexes the plan
// proof must cover.
var planReadModelTables = []string{
	"sbom_components_current", "security_scanning_alerts_current", "cicd_runs_current", "cicd_deployments_current",
}

// seedPlanRows fills every read model with rows whose filter columns have
// realistic cardinality, so the planner's choice reflects a populated table.
func seedPlanRows(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	// Rows spread over many scopes, as in production: a single-scope seed lets
	// the planner serve a repository filter from the scope-led primary key.
	for i := range planScopes {
		scope := fmt.Sprintf("scope-plan-%d", i)
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC))
	}
	mustExecLive(ctx, t, db, `
INSERT INTO sbom_components_current (scope_id, document_id, component_key, generation_id, purl, package_name,
  ecosystem, version, licenses, subject_digest, repository_ids, workload_ids, observed_at)
SELECT 'scope-plan-' || (g % 40), 'doc-' || (g % 400), 'c-' || g, 'gen-scope-plan-' || (g % 40),
  'pkg:npm/lib-' || (g % 3000) || '@' || (g % 17) || '.0.0', 'lib-' || (g % 3000),
  (ARRAY['npm','pypi','maven','golang','cargo'])[1 + g % 5], (g % 17) || '.0.0',
  ARRAY[(ARRAY['MIT','Apache-2.0','BSD-3-Clause','GPL-3.0','ISC'])[1 + g % 5] || '-' || (g % 40)],
  'sha256:' || encode(sha256(convert_to('subject' || (g % 400), 'UTF8')), 'hex'), ARRAY['repository:r_' || (g % 500)], ARRAY['workload:w_' || (g % 700)], now()
FROM generate_series(1, 20000) AS g`)
	mustExecLive(ctx, t, db, `
INSERT INTO security_scanning_alerts_current (scope_id, alert_kind, provider, repository_id, alert_key, generation_id,
  state, severity, rule_id, secret_type, provider_updated_at, observed_at)
SELECT 'scope-plan-' || (g % 40), CASE WHEN g % 2 = 0 THEN 'code_scanning' ELSE 'secret_scanning' END, 'github',
  'repository:r_' || (g % 500), g::text, 'gen-scope-plan-' || (g % 40),
  (ARRAY['open','dismissed','fixed','resolved'])[1 + g % 4],
  CASE WHEN g % 2 = 0 THEN (ARRAY['critical','high','medium','low','warning','note'])[1 + g % 6] ELSE '' END,
  CASE WHEN g % 2 = 0 THEN 'rule/' || (g % 900) ELSE '' END,
  CASE WHEN g % 2 = 1 THEN 'secret_type_' || (g % 200) ELSE '' END, now() - (g || ' minutes')::interval, now()
FROM generate_series(1, 20000) AS g`)
	mustExecLive(ctx, t, db, `
INSERT INTO cicd_runs_current (scope_id, provider, run_id, run_attempt, generation_id, repository_id, workflow_name,
  commit_sha, branch, environment, status, started_at, observed_at)
SELECT 'scope-plan-' || (g % 40), 'github_actions', g::text, '1', 'gen-scope-plan-' || (g % 40), 'repository:r_' || (g % 500), 'workflow-' || (g % 800),
  encode(sha256(convert_to('commit' || g, 'UTF8')), 'hex'), 'branch-' || (g % 2000), CASE WHEN g % 3 = 0 THEN 'env-' || (g % 300) ELSE '' END,
  (ARRAY['queued','in_progress','completed','waiting'])[1 + g % 4], now() - (g || ' minutes')::interval, now()
FROM generate_series(1, 20000) AS g`)
	mustExecLive(ctx, t, db, `
INSERT INTO cicd_deployments_current (scope_id, provider, deployment_id, generation_id, repository_id, environment,
  commit_sha, branch, status, provider_created_at, observed_at)
SELECT 'scope-plan-' || (g % 40), 'github', g::text, 'gen-scope-plan-' || (g % 40), 'repository:r_' || (g % 500), 'env-' || (g % 300),
  encode(sha256(convert_to('deploy' || g, 'UTF8')), 'hex'), 'branch-' || (g % 2000),
  (ARRAY['success','failure','in_progress','queued','error','inactive'])[1 + g % 6], now() - (g || ' minutes')::interval, now()
FROM generate_series(1, 20000) AS g`)
	// VACUUM, not just ANALYZE: bulk seeding leaves GIN fastupdate pending
	// lists and an unset visibility map that skew the planner.
	for _, table := range planReadModelTables {
		mustExecLive(ctx, t, db, `VACUUM ANALYZE `+table)
	}
}

// explainIndexes runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) and returns the
// index names the plan touches plus whether any node is a sequential scan.
func explainIndexes(ctx context.Context, t *testing.T, db *sql.DB, label, query string, args ...any) ([]string, bool) {
	t.Helper()
	var raw []byte
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN: %v\nSQL: %s", label, err, query)
	}
	var doc []map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := doc[0]["Plan"].(map[string]any)
	var indexes []string
	seqScan := false
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if name, ok := node["Index Name"].(string); ok {
			indexes = append(indexes, name)
		}
		if node["Node Type"] == "Seq Scan" {
			seqScan = true
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if m, ok := child.(map[string]any); ok {
				walk(m)
			}
		}
	}
	walk(plan)
	t.Logf("PG EXPLAIN [%s]: exec_ms=%v root=%v indexes=%v", label, doc[0]["Execution Time"], plan["Node Type"], indexes)
	return indexes, seqScan
}

// TestSupplyChainReadModelsIndexPlansLive proves each operator filter the
// read models promise is served by its index, not a sequential scan.
func TestSupplyChainReadModelsIndexPlansLive(t *testing.T) {
	ctx, db, _ := openReadModelProofDB(t)
	seedPlanRows(ctx, t, db)
	cases := []struct {
		label string
		query string
		args  []any
		want  string
	}{
		{"sbom purl", `SELECT document_id FROM sbom_components_current WHERE purl = $1`, []any{"pkg:npm/lib-42@8.0.0"}, "sbom_components_current_purl_idx"},
		{"sbom package version", `SELECT purl FROM sbom_components_current WHERE package_name = $1 AND version = $2`, []any{"lib-42", "8.0.0"}, "sbom_components_current_package_version_idx"},
		{"sbom version", `SELECT purl FROM sbom_components_current WHERE version = $1`, []any{"8.0.0"}, "sbom_components_current_version_idx"},
		{"sbom ecosystem package", `SELECT purl FROM sbom_components_current WHERE ecosystem = $1 AND package_name = $2`, []any{"maven", "lib-42"}, "sbom_components_current_ecosystem_package_idx"},
		{"sbom subject digest", `SELECT purl FROM sbom_components_current WHERE subject_digest = $1`, []any{"sha256:" + sha256Hex("subject7")}, "sbom_components_current_subject_digest_idx"},
		{"sbom license", `SELECT purl FROM sbom_components_current WHERE licenses @> ARRAY[$1]::text[]`, []any{"MIT-5"}, "sbom_components_current_licenses_gin_idx"},
		{"sbom repository", `SELECT purl FROM sbom_components_current WHERE repository_ids @> ARRAY[$1]::text[]`, []any{"repository:r_7"}, "sbom_components_current_repository_ids_gin_idx"},
		{"sbom workload", `SELECT purl FROM sbom_components_current WHERE workload_ids @> ARRAY[$1]::text[]`, []any{"workload:w_7"}, "sbom_components_current_workload_ids_gin_idx"},
		{"alerts repository", `SELECT alert_key FROM security_scanning_alerts_current WHERE repository_id = $1 AND alert_kind = $2`, []any{"repository:r_7", "secret_scanning"}, "security_scanning_alerts_current_repository_idx"},
		{"alerts rule", `SELECT alert_key FROM security_scanning_alerts_current WHERE rule_id = $1`, []any{"rule/42"}, "security_scanning_alerts_current_rule_idx"},
		{"alerts secret type", `SELECT alert_key FROM security_scanning_alerts_current WHERE secret_type = $1`, []any{"secret_type_7"}, "security_scanning_alerts_current_secret_type_idx"},
		{"alerts kind severity", `SELECT alert_key FROM security_scanning_alerts_current WHERE alert_kind = $1 AND severity = $2 ORDER BY provider_updated_at DESC, alert_key ASC LIMIT 50`, []any{"code_scanning", "critical"}, "security_scanning_alerts_current_kind_severity_idx"},
		{"alerts kind state severity", `SELECT alert_key FROM security_scanning_alerts_current WHERE alert_kind = $1 AND state = $2 AND severity = $3 LIMIT 50`, []any{"code_scanning", "open", "critical"}, "security_scanning_alerts_current_kind_state_idx"},
		{"runs repository", `SELECT run_id FROM cicd_runs_current WHERE repository_id = $1 ORDER BY started_at DESC LIMIT 20`, []any{"repository:r_7"}, "cicd_runs_current_repository_idx"},
		{"runs workflow", `SELECT run_id FROM cicd_runs_current WHERE workflow_name = $1`, []any{"workflow-7"}, "cicd_runs_current_workflow_idx"},
		{"runs commit", `SELECT run_id FROM cicd_runs_current WHERE commit_sha = $1`, []any{sha256Hex("commit7")}, "cicd_runs_current_commit_idx"},
		{"runs branch", `SELECT run_id FROM cicd_runs_current WHERE branch = $1`, []any{"branch-7"}, "cicd_runs_current_branch_idx"},
		{"runs environment", `SELECT run_id FROM cicd_runs_current WHERE environment = $1`, []any{"env-9"}, "cicd_runs_current_environment_idx"},
		{"runs status", `SELECT run_id FROM cicd_runs_current WHERE status = $1 ORDER BY started_at DESC LIMIT 20`, []any{"waiting"}, "cicd_runs_current_status_idx"},
		{"deployments repository", `SELECT deployment_id FROM cicd_deployments_current WHERE repository_id = $1 AND environment = $2 ORDER BY provider_created_at DESC LIMIT 20`, []any{"repository:r_7", "env-7"}, "cicd_deployments_current_repository_idx"},
		{"deployments commit", `SELECT deployment_id FROM cicd_deployments_current WHERE commit_sha = $1`, []any{sha256Hex("deploy7")}, "cicd_deployments_current_commit_idx"},
		{"deployments branch", `SELECT deployment_id FROM cicd_deployments_current WHERE branch = $1`, []any{"branch-7"}, "cicd_deployments_current_branch_idx"},
		{"deployments environment", `SELECT deployment_id FROM cicd_deployments_current WHERE environment = $1 AND status = $2`, []any{"env-7", "success"}, "cicd_deployments_current_environment_idx"},
		{"deployments status", `SELECT deployment_id FROM cicd_deployments_current WHERE status = $1 ORDER BY provider_created_at DESC LIMIT 20`, []any{"error"}, "cicd_deployments_current_status_idx"},
	}
	covered := map[string]bool{}
	for _, tc := range cases {
		indexes, seqScan := explainIndexes(ctx, t, db, tc.label, tc.query, tc.args...)
		if seqScan {
			t.Errorf("%s: plan uses a sequential scan, want %s", tc.label, tc.want)
		}
		if !slices.Contains(indexes, tc.want) {
			t.Errorf("%s: plan indexes = %v, want %s", tc.label, indexes, tc.want)
			continue
		}
		covered[tc.want] = true
	}
	// Every non-primary-key index migration 497 creates must have a case
	// whose plan used it, so an index cannot land without a proven query.
	for _, index := range readModelSecondaryIndexes(ctx, t, db) {
		if !covered[index] {
			t.Errorf("index %s has no passing EXPLAIN plan case", index)
		}
	}
}

// readModelSecondaryIndexes lists every index on the read model tables other
// than their primary keys, sorted by name.
func readModelSecondaryIndexes(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT i.indexname
FROM pg_indexes AS i
JOIN pg_class AS c ON c.relname = i.indexname
JOIN pg_index AS x ON x.indexrelid = c.oid
WHERE i.schemaname = current_schema()
  AND i.tablename = ANY($1::text[])
  AND NOT x.indisprimary`, array.StringArray(planReadModelTables))
	if err != nil {
		t.Fatalf("list read model indexes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan read model index: %v", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate read model indexes: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("no read model indexes found; migration 497 did not apply")
	}
	sort.Strings(out)
	return out
}
