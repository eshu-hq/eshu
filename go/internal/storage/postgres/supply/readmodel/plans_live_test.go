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

	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

// explainPlanStats runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) and returns
// the index names touched, whether any node is a sequential scan, and total
// Rows Removed by Filter across the plan tree.
func explainPlanStats(ctx context.Context, t *testing.T, db *sql.DB, label, query string, args ...any) ([]string, bool, int64) {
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
	var rowsRemoved int64
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if name, ok := node["Index Name"].(string); ok {
			indexes = append(indexes, name)
		}
		if node["Node Type"] == "Seq Scan" {
			seqScan = true
		}
		if removed, ok := node["Rows Removed by Filter"].(float64); ok {
			rowsRemoved += int64(removed)
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if m, ok := child.(map[string]any); ok {
				walk(m)
			}
		}
	}
	walk(plan)
	t.Logf("PG EXPLAIN [%s]: exec_ms=%v root=%v indexes=%v rows_removed_by_filter=%d", label, doc[0]["Execution Time"], plan["Node Type"], indexes, rowsRemoved)
	return indexes, seqScan, rowsRemoved
}

// explainIndexes runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) and returns the
// index names the plan touches plus whether any node is a sequential scan.
func explainIndexes(ctx context.Context, t *testing.T, db *sql.DB, label, query string, args ...any) ([]string, bool) {
	t.Helper()
	indexes, seqScan, _ := explainPlanStats(ctx, t, db, label, query, args...)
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
		{"alerts kind updated browse", `SELECT alert_key FROM security_scanning_alerts_current WHERE alert_kind = $1 ORDER BY provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC LIMIT 50`, []any{"code_scanning"}, "security_scanning_alerts_current_kind_updated_idx"},
		{"alerts kind state severity", `SELECT alert_key FROM security_scanning_alerts_current WHERE alert_kind = $1 AND state = $2 AND severity = $3 LIMIT 50`, []any{"code_scanning", "open", "critical"}, "security_scanning_alerts_current_kind_state_idx"},
		{"runs repository", `SELECT run_id FROM cicd_runs_current WHERE repository_id = $1 ORDER BY started_at DESC LIMIT 20`, []any{"repository:r_7"}, "cicd_runs_current_repository_idx"},
		{"runs started browse", `SELECT run_id FROM cicd_runs_current ORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC LIMIT 50`, nil, "cicd_runs_current_started_browse_idx"},
		{"runs workflow", `SELECT run_id FROM cicd_runs_current WHERE workflow_name = $1`, []any{"workflow-7"}, "cicd_runs_current_workflow_idx"},
		{"runs commit", `SELECT run_id FROM cicd_runs_current WHERE commit_sha = $1`, []any{sha256Hex("commit7")}, "cicd_runs_current_commit_idx"},
		{"runs branch", `SELECT run_id FROM cicd_runs_current WHERE branch = $1`, []any{"branch-7"}, "cicd_runs_current_branch_idx"},
		{"runs environment", `SELECT run_id FROM cicd_runs_current WHERE environment = $1`, []any{"env-9"}, "cicd_runs_current_environment_idx"},
		{"runs status", `SELECT started_at FROM cicd_runs_current WHERE status = $1 ORDER BY started_at DESC LIMIT 50`, []any{"waiting"}, "cicd_runs_current_status_idx"},
		{"deployments repository", `SELECT deployment_id FROM cicd_deployments_current WHERE repository_id = $1 AND environment = $2 ORDER BY provider_created_at DESC LIMIT 20`, []any{"repository:r_7", "env-7"}, "cicd_deployments_current_repository_idx"},
		{"deployments created browse", `SELECT deployment_id FROM cicd_deployments_current ORDER BY provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC LIMIT 50`, nil, "cicd_deployments_current_created_browse_idx"},
		{"deployments commit", `SELECT deployment_id FROM cicd_deployments_current WHERE commit_sha = $1`, []any{sha256Hex("deploy7")}, "cicd_deployments_current_commit_idx"},
		{"deployments branch", `SELECT deployment_id FROM cicd_deployments_current WHERE branch = $1`, []any{"branch-7"}, "cicd_deployments_current_branch_idx"},
		{"deployments environment", `SELECT deployment_id FROM cicd_deployments_current WHERE environment = $1 AND status = $2`, []any{"env-7", "success"}, "cicd_deployments_current_environment_idx"},
		{"deployments status", `SELECT provider_created_at FROM cicd_deployments_current WHERE status = $1 ORDER BY provider_created_at DESC LIMIT 50`, []any{"error"}, "cicd_deployments_current_status_idx"},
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

type liveSQLReadStore struct{ db *sql.DB }

func (s liveSQLReadStore) QueryContext(ctx context.Context, query string, args ...any) (pgdb.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

func (s liveSQLReadStore) QueryRowContext(ctx context.Context, query string, args ...any) pgdb.Row {
	return s.db.QueryRowContext(ctx, query, args...)
}

func (s liveSQLReadStore) BeginReadOnlySnapshot(ctx context.Context) (pgdb.ReadTransaction, error) {
	return nil, fmt.Errorf("BeginReadOnlySnapshot unused in readmodel plan proof")
}

// TestSupplyChainReadModelEndpointsExplainAndPageLive executes the exact
// shipped SQL builders and Postgres stores behind all five #12259 read-model
// endpoints against 20,000 seeded rows per table, verifying zero Seq Scan in
// EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) and disjoint keyset cursor paging.
func TestSupplyChainReadModelEndpointsExplainAndPageLive(t *testing.T) {
	ctx, db, _ := openReadModelProofDB(t)
	seedPlanRows(ctx, t, db)

	reader := liveSQLReadStore{db: db}
	supplyStore := supplyreadmodel.NewPostgresStoreWithReadStore(reader)
	cicdStore := cicd.NewPostgresReadModelStoreWithReadStore(reader)
	allSupply := supplyreadmodel.Grant{AllScopes: true}
	allCICD := cicd.ReadModelGrant{AllScopes: true}

	assertNoSeqScan := func(label, query string, args []any) {
		t.Helper()
		indexes, seqScan := explainIndexes(ctx, t, db, label, query, args...)
		if seqScan || len(indexes) == 0 {
			t.Fatalf("%s: seqScan=%v indexes=%v (must use index with zero Seq Scan)\nSQL: %s", label, seqScan, indexes, query)
		}
	}

	// 1. sbom_components_current: browse + repo filter + page-2 cursor.
	sbomF1 := supplyreadmodel.SBOMComponentFilter{Grant: allSupply, Limit: 10}
	q, a := supplyreadmodel.BuildListSBOMComponentsQuery(sbomF1)
	assertNoSeqScan("endpoint sbom browse", q, a)
	sbomP1, err := supplyStore.ListSBOMComponents(ctx, sbomF1)
	if err != nil || len(sbomP1) != 10 {
		t.Fatalf("ListSBOMComponents page 1 = (%d, %v), want 10", len(sbomP1), err)
	}
	lastSBOM := sbomP1[len(sbomP1)-1]
	sbomF2 := supplyreadmodel.SBOMComponentFilter{
		Grant: allSupply, Limit: 10,
		After: &supplyreadmodel.SBOMComponentKeyset{ScopeID: lastSBOM.ScopeID, DocumentID: lastSBOM.DocumentID, ComponentKey: lastSBOM.ComponentKey},
	}
	q, a = supplyreadmodel.BuildListSBOMComponentsQuery(sbomF2)
	assertNoSeqScan("endpoint sbom page2", q, a)
	sbomP2, err := supplyStore.ListSBOMComponents(ctx, sbomF2)
	if err != nil || len(sbomP2) != 10 || sbomP2[0].ComponentKey == lastSBOM.ComponentKey {
		t.Fatalf("ListSBOMComponents page 2 = (%d, %v), overlap=%v", len(sbomP2), err, len(sbomP2) > 0 && sbomP2[0].ComponentKey == lastSBOM.ComponentKey)
	}
	q, a = supplyreadmodel.BuildListSBOMComponentsQuery(supplyreadmodel.SBOMComponentFilter{
		Match: supplyreadmodel.SBOMComponentMatch{RepositoryID: "repository:r_7"}, Grant: allSupply, Limit: 10,
	})
	assertNoSeqScan("endpoint sbom repo filter", q, a)

	// 2. code_scanning alerts: browse + severity filter + page-2 cursor.
	codeF1 := supplyreadmodel.ScanningAlertFilter{Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning}, Grant: allSupply, Limit: 10}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(codeF1)
	assertNoSeqScan("endpoint code_scanning browse", q, a)
	codeP1, err := supplyStore.ListCodeScanningAlerts(ctx, codeF1)
	if err != nil || len(codeP1) != 10 {
		t.Fatalf("ListCodeScanningAlerts page 1 = (%d, %v), want 10", len(codeP1), err)
	}
	lastCode := codeP1[len(codeP1)-1]
	codeF2 := supplyreadmodel.ScanningAlertFilter{
		Match: codeF1.Match, Grant: allSupply, Limit: 10,
		After: &supplyreadmodel.ScanningAlertKeyset{ProviderUpdatedAt: lastCode.ProviderUpdatedAt, AlertKey: lastCode.AlertKey, ScopeID: lastCode.ScopeID, Provider: lastCode.Provider, RepositoryID: lastCode.RepositoryID},
	}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(codeF2)
	assertNoSeqScan("endpoint code_scanning page2", q, a)
	codeP2, err := supplyStore.ListCodeScanningAlerts(ctx, codeF2)
	if err != nil || len(codeP2) != 10 || codeP2[0].AlertKey == lastCode.AlertKey {
		t.Fatalf("ListCodeScanningAlerts page 2 = (%d, %v)", len(codeP2), err)
	}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, Severity: "critical"}, Grant: allSupply, Limit: 10,
	})
	assertNoSeqScan("endpoint code_scanning severity filter", q, a)

	// 3. secret_scanning alerts: browse + secret_type filter + page-2 cursor.
	secF1 := supplyreadmodel.ScanningAlertFilter{Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindSecretScanning}, Grant: allSupply, Limit: 10}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(secF1)
	assertNoSeqScan("endpoint secret_scanning browse", q, a)
	secP1, err := supplyStore.ListSecretScanningAlerts(ctx, secF1)
	if err != nil || len(secP1) != 10 {
		t.Fatalf("ListSecretScanningAlerts page 1 = (%d, %v), want 10", len(secP1), err)
	}
	lastSec := secP1[len(secP1)-1]
	secF2 := supplyreadmodel.ScanningAlertFilter{
		Match: secF1.Match, Grant: allSupply, Limit: 10,
		After: &supplyreadmodel.ScanningAlertKeyset{ProviderUpdatedAt: lastSec.ProviderUpdatedAt, AlertKey: lastSec.AlertKey, ScopeID: lastSec.ScopeID, Provider: lastSec.Provider, RepositoryID: lastSec.RepositoryID},
	}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(secF2)
	assertNoSeqScan("endpoint secret_scanning page2", q, a)
	secP2, err := supplyStore.ListSecretScanningAlerts(ctx, secF2)
	if err != nil || len(secP2) != 10 || secP2[0].AlertKey == lastSec.AlertKey {
		t.Fatalf("ListSecretScanningAlerts page 2 = (%d, %v)", len(secP2), err)
	}
	q, a = supplyreadmodel.BuildListScanningAlertsQuery(supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindSecretScanning, SecretType: "secret_type_7"}, Grant: allSupply, Limit: 10,
	})
	assertNoSeqScan("endpoint secret_scanning secret_type filter", q, a)

	// 4. cicd_runs_current: browse + repo filter + page-2 cursor.
	runF1 := cicd.RunsFilter{Grant: allCICD, Limit: 10}
	q, a = cicd.BuildListRunsQuery(runF1)
	assertNoSeqScan("endpoint cicd_runs browse", q, a)
	runP1, err := cicdStore.ListRuns(ctx, runF1)
	if err != nil || len(runP1) != 10 {
		t.Fatalf("ListRuns page 1 = (%d, %v), want 10", len(runP1), err)
	}
	lastRun := runP1[len(runP1)-1]
	runF2 := cicd.RunsFilter{
		Grant: allCICD, Limit: 10,
		After: &cicd.RunKeyset{StartedAt: lastRun.StartedAt, ScopeID: lastRun.ScopeID, Provider: lastRun.Provider, RunID: lastRun.RunID, RunAttempt: lastRun.RunAttempt},
	}
	q, a = cicd.BuildListRunsQuery(runF2)
	assertNoSeqScan("endpoint cicd_runs page2", q, a)
	runP2, err := cicdStore.ListRuns(ctx, runF2)
	if err != nil || len(runP2) != 10 || runP2[0].RunID == lastRun.RunID {
		t.Fatalf("ListRuns page 2 = (%d, %v)", len(runP2), err)
	}
	q, a = cicd.BuildListRunsQuery(cicd.RunsFilter{Match: cicd.RunMatch{RepositoryID: "repository:r_7"}, Grant: allCICD, Limit: 10})
	assertNoSeqScan("endpoint cicd_runs repo filter", q, a)

	// 5. cicd_deployments_current: browse + repo filter + page-2 cursor.
	depF1 := cicd.DeploymentsFilter{Grant: allCICD, Limit: 10}
	q, a = cicd.BuildListDeploymentsQuery(depF1)
	assertNoSeqScan("endpoint cicd_deployments browse", q, a)
	depP1, err := cicdStore.ListDeployments(ctx, depF1)
	if err != nil || len(depP1) != 10 {
		t.Fatalf("ListDeployments page 1 = (%d, %v), want 10", len(depP1), err)
	}
	lastDep := depP1[len(depP1)-1]
	depF2 := cicd.DeploymentsFilter{
		Grant: allCICD, Limit: 10,
		After: &cicd.DeploymentKeyset{ProviderCreatedAt: lastDep.ProviderCreatedAt, ScopeID: lastDep.ScopeID, Provider: lastDep.Provider, DeploymentID: lastDep.DeploymentID},
	}
	q, a = cicd.BuildListDeploymentsQuery(depF2)
	assertNoSeqScan("endpoint cicd_deployments page2", q, a)
	depP2, err := cicdStore.ListDeployments(ctx, depF2)
	if err != nil || len(depP2) != 10 || depP2[0].DeploymentID == lastDep.DeploymentID {
		t.Fatalf("ListDeployments page 2 = (%d, %v)", len(depP2), err)
	}
	q, a = cicd.BuildListDeploymentsQuery(cicd.DeploymentsFilter{Match: cicd.DeploymentMatch{RepositoryID: "repository:r_7"}, Grant: allCICD, Limit: 10})
	assertNoSeqScan("endpoint cicd_deployments repo filter", q, a)
}

// TestSupplyChainReadModelDeepCursorSeekLive proves P2-4 on live Postgres 18:
// deep cursor pages on security_scanning_alerts_current, cicd_runs_current,
// and cicd_deployments_current perform a direct B-tree index seek via the
// leading timestamp <= $cursor bound (zero Seq Scan, minimal Rows Removed by
// Filter instead of scanning 15,000 newer rows).
func TestSupplyChainReadModelDeepCursorSeekLive(t *testing.T) {
	ctx, db, _ := openReadModelProofDB(t)
	seedPlanRows(ctx, t, db)

	allSupply := supplyreadmodel.Grant{AllScopes: true}
	allCICD := cicd.ReadModelGrant{AllScopes: true}

	assertDeepSeek := func(label, query string, args []any) {
		t.Helper()
		indexes, seqScan, rowsRemoved := explainPlanStats(ctx, t, db, label, query, args...)
		if seqScan || len(indexes) == 0 {
			t.Fatalf("%s: seqScan=%v indexes=%v (must use index with zero Seq Scan)\nSQL: %s", label, seqScan, indexes, query)
		}
		if rowsRemoved > 20 {
			t.Fatalf("%s: rowsRemovedByFilter=%d, want <= 20 (cursor failed to index-seek deep page)\nSQL: %s", label, rowsRemoved, query)
		}
	}

	var deepAlertTS time.Time
	var deepAlertKey, deepAlertScope, deepAlertProvider, deepAlertRepo string
	if err := db.QueryRowContext(ctx, `
SELECT provider_updated_at, alert_key, scope_id, provider, repository_id
FROM security_scanning_alerts_current
WHERE alert_kind = 'code_scanning'
ORDER BY provider_updated_at DESC, alert_key ASC, scope_id ASC, provider ASC, repository_id ASC
OFFSET 8000 LIMIT 1`).Scan(&deepAlertTS, &deepAlertKey, &deepAlertScope, &deepAlertProvider, &deepAlertRepo); err != nil {
		t.Fatalf("select deep alert cursor: %v", err)
	}
	q, a := supplyreadmodel.BuildListScanningAlertsQuery(supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning},
		Grant: allSupply,
		After: &supplyreadmodel.ScanningAlertKeyset{
			ProviderUpdatedAt: &deepAlertTS,
			AlertKey:          deepAlertKey,
			ScopeID:           deepAlertScope,
			Provider:          deepAlertProvider,
			RepositoryID:      deepAlertRepo,
		},
		Limit: 25,
	})
	assertDeepSeek("deep-page code_scanning cursor seek", q, a)

	var deepRunTS time.Time
	var deepRunScope, deepRunProv, deepRunID, deepRunAttempt string
	if err := db.QueryRowContext(ctx, `
SELECT started_at, scope_id, provider, run_id, run_attempt
FROM cicd_runs_current
ORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC
OFFSET 15000 LIMIT 1`).Scan(&deepRunTS, &deepRunScope, &deepRunProv, &deepRunID, &deepRunAttempt); err != nil {
		t.Fatalf("select deep run cursor: %v", err)
	}
	q, a = cicd.BuildListRunsQuery(cicd.RunsFilter{
		Grant: allCICD,
		After: &cicd.RunKeyset{
			StartedAt:  &deepRunTS,
			ScopeID:    deepRunScope,
			Provider:   deepRunProv,
			RunID:      deepRunID,
			RunAttempt: deepRunAttempt,
		},
		Limit: 25,
	})
	assertDeepSeek("deep-page cicd_runs cursor seek", q, a)

	var deepDepTS time.Time
	var deepDepScope, deepDepProv, deepDepID string
	if err := db.QueryRowContext(ctx, `
SELECT provider_created_at, scope_id, provider, deployment_id
FROM cicd_deployments_current
ORDER BY provider_created_at DESC, scope_id ASC, provider ASC, deployment_id ASC
OFFSET 15000 LIMIT 1`).Scan(&deepDepTS, &deepDepScope, &deepDepProv, &deepDepID); err != nil {
		t.Fatalf("select deep deployment cursor: %v", err)
	}
	q, a = cicd.BuildListDeploymentsQuery(cicd.DeploymentsFilter{
		Grant: allCICD,
		After: &cicd.DeploymentKeyset{
			ProviderCreatedAt: &deepDepTS,
			ScopeID:           deepDepScope,
			Provider:          deepDepProv,
			DeploymentID:      deepDepID,
		},
		Limit: 25,
	})
	assertDeepSeek("deep-page cicd_deployments cursor seek", q, a)
}
