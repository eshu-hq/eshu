// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920/#11944 disposable PostgreSQL 18.7 proof on the full post-524 LIST-partitioned fact_records schema (all 8 fact_records_* leaves seeded with 8,000+ rows) proving exact partition pruning, preserved partial-index usability, shared-hit reduction, and bidirectional EXCEPT ALL 0/0 parity under both force_custom_plan and force_generic_plan across incident, authorizer, workitem, support (jira_issue_link, routing), security/progress (work_item_adapter, regression_adapter), and service_story_target_support readers; reads ESHU_POSTGRES_DSN with its disposable opt-in
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	incidentstore "github.com/eshu-hq/eshu/go/internal/query/incident/store"
	"github.com/eshu-hq/eshu/go/internal/query/security/progress"
	"github.com/eshu-hq/eshu/go/internal/query/support"
	"github.com/eshu-hq/eshu/go/internal/query/workitem"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type opsPruningPlanDoc struct {
	PlanningTime  float64            `json:"Planning Time"`
	ExecutionTime float64            `json:"Execution Time"`
	Plan          opsPruningPlanNode `json:"Plan"`
}

type opsPruningPlanNode struct {
	NodeType     string               `json:"Node Type"`
	RelationName string               `json:"Relation Name"`
	IndexName    string               `json:"Index Name"`
	ActualLoops  float64              `json:"Actual Loops"`
	SharedHit    int64                `json:"Shared Hit Blocks"`
	Plans        []opsPruningPlanNode `json:"Plans"`
}

type opsPruningExplainStats struct {
	Leaves        []string
	Indexes       []string
	RootSharedHit int64
	PlanningMS    float64
	ExecutionMS   float64
}

type capturedQueryCall struct {
	query string
	args  []any
}

type opsPruningCaptureQueryer struct {
	inner db.Queryer
	calls []capturedQueryCall
}

func (c *opsPruningCaptureQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.calls = append(c.calls, capturedQueryCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	return c.inner.QueryContext(ctx, query, args...)
}

var opsStripDomainFamilyRE = regexp.MustCompile(
	`(?i)(?:\bAND\s+(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'|\b(?:[a-z_][a-z0-9_]*\.)?domain_family\s*=\s*'[a-z_]+'\s+AND\b)`,
)

func stripOpsDomainFamilyPredicates(query string) string {
	return opsStripDomainFamilyRE.ReplaceAllString(query, "")
}

func collectOpsPlanLeavesAndIndexes(node opsPruningPlanNode, leafSet, indexSet map[string]bool) {
	if strings.HasPrefix(node.RelationName, "fact_records_") && node.ActualLoops > 0 {
		leafSet[node.RelationName] = true
		if node.IndexName != "" {
			indexSet[node.IndexName] = true
		}
	}
	for _, child := range node.Plans {
		collectOpsPlanLeavesAndIndexes(child, leafSet, indexSet)
	}
}

func explainOpsPreparedPlan(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	planMode string,
	query string,
	args []any,
) opsPruningExplainStats {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()

	trimmed := strings.TrimSuffix(strings.TrimSpace(query), ";")
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+trimmed); err != nil {
		t.Fatalf("PREPARE %s (%s): %v\nSQL:\n%s", stmtName, planMode, err, trimmed)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	execSQL := buildOpsExecuteStatement(t, stmtName, args)
	var raw []byte
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execSQL).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s (%s): %v\nEXEC: %s", stmtName, planMode, err, execSQL)
	}

	var docs []opsPruningPlanDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain json for %s: err=%v docs=%d", stmtName, err, len(docs))
	}

	leafSet := map[string]bool{}
	indexSet := map[string]bool{}
	collectOpsPlanLeavesAndIndexes(docs[0].Plan, leafSet, indexSet)

	leaves := make([]string, 0, len(leafSet))
	for leaf := range leafSet {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)

	indexes := make([]string, 0, len(indexSet))
	for idx := range indexSet {
		indexes = append(indexes, idx)
	}
	slices.Sort(indexes)

	return opsPruningExplainStats{
		Leaves:        leaves,
		Indexes:       indexes,
		RootSharedHit: docs[0].Plan.SharedHit,
		PlanningMS:    docs[0].PlanningTime,
		ExecutionMS:   docs[0].ExecutionTime,
	}
}

func buildOpsExecuteStatement(t *testing.T, name string, args []any) string {
	t.Helper()
	if len(args) == 0 {
		return "EXECUTE " + name
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	literals := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == nil {
			literals = append(literals, "NULL")
			continue
		}
		switch v := arg.(type) {
		case string:
			literals = append(literals, quote(v))
		case int:
			literals = append(literals, fmt.Sprintf("%d", v))
		case int64:
			literals = append(literals, fmt.Sprintf("%d", v))
		case bool:
			literals = append(literals, fmt.Sprintf("%t", v))
		case time.Time:
			literals = append(literals, quote(v.UTC().Format(time.RFC3339Nano)))
		case driver.Valuer:
			val, err := v.Value()
			if err != nil {
				t.Fatalf("render driver.Valuer arg: %v", err)
			}
			if val == nil {
				literals = append(literals, "NULL")
				continue
			}
			s, ok := val.(string)
			if !ok {
				t.Fatalf("driver.Valuer rendered as %T, want string", val)
			}
			literals = append(literals, quote(s))
		default:
			t.Fatalf("EXECUTE %s unsupported arg type %T", name, arg)
		}
	}
	return "EXECUTE " + name + "(" + strings.Join(literals, ", ") + ")"
}

func assertOpsBidirectionalParity(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	label string,
	beforeSQL string,
	afterSQL string,
	args []any,
) int64 {
	t.Helper()
	bTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(beforeSQL), ";"))
	aTrim := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(afterSQL), ";"))
	paritySQL := fmt.Sprintf(`
SELECT
  (SELECT COUNT(*) FROM (%s) AS _b_cnt),
  (SELECT COUNT(*) FROM (%s) AS _a_cnt),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_b)::text FROM (%s) AS _b
    EXCEPT ALL
    SELECT row_to_json(_a)::text FROM (%s) AS _a
  ) AS _b_minus_a),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_a)::text FROM (%s) AS _a
    EXCEPT ALL
    SELECT row_to_json(_b)::text FROM (%s) AS _b
  ) AS _a_minus_b)`, bTrim, aTrim, bTrim, aTrim, aTrim, bTrim)
	var beforeCount, afterCount, bMinusA, aMinusB int64
	if err := database.QueryRowContext(ctx, paritySQL, args...).Scan(&beforeCount, &afterCount, &bMinusA, &aMinusB); err != nil {
		t.Fatalf("%s EXCEPT ALL parity failed: %v", label, err)
	}
	if bMinusA != 0 || aMinusB != 0 || beforeCount != afterCount {
		t.Fatalf("%s parity mismatch: before=%d after=%d bMinusA=%d aMinusB=%d",
			label, beforeCount, afterCount, bMinusA, aMinusB)
	}
	if afterCount == 0 {
		t.Fatalf("%s returned 0 rows; positive parity proof is vacuous", label)
	}
	return afterCount
}

func seedOperationsPruningCorpus(t *testing.T, ctx context.Context, database *sql.DB, now time.Time) {
	t.Helper()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed corpus: %v\nSQL:\n%s", err, stmt)
		}
	}

	scopes := []struct {
		scopeID, scopeKind, sourceSystem, sourceKey, collectorKind, genID string
	}{
		{"scope:ops:code", "repository", "git", "repo:ops-prune", "git", "gen:ops:code"},
		{"scope:ops:docs", "documentation", "docs", "docs:ops-prune", "docs", "gen:ops:docs"},
		{"scope:ops:cloud", "cloud_account", "aws", "aws:123456789012:us-east-1", "aws", "gen:ops:cloud"},
		{"scope:ops:iam", "cloud_account", "aws", "aws:iam:ops-prune", "aws_iam", "gen:ops:iam"},
		{"scope:ops:k8s", "cluster", "kubernetes_live", "cluster:ops-prune", "kubernetes_live", "gen:ops:k8s"},
		{"scope:ops:supply", "vulnerability_intelligence", "vulnerability_intelligence", "vuln:ops-prune", "vulnerability_intelligence", "gen:ops:supply"},
		{"scope:ops:pagerduty", "incident", "pagerduty", "pd:ops-prune", "pagerduty", "gen:ops:pagerduty"},
		{"scope:ops:jira", "work_item", "jira", "jira:ops-prune", "jira", "gen:ops:jira"},
		{"scope:ops:catalog", "service_catalog", "service_catalog", "cat:ops-prune", "service_catalog", "gen:ops:catalog"},
		{"aws:123456789012:us-east-1", "cloud_account", "aws", "aws:123456789012:us-east-1", "aws", "gen:ops:aws-drift"},
		{"scope:ops:reducer", "reducer", "reducer", "reducer:ops-prune", "reducer", "gen:ops:reducer"},
	}
	for _, sc := range scopes {
		exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, $3, $4, $5, $1, $6, $6, 'active', $7, '{}'::jsonb)`,
			sc.scopeID, sc.scopeKind, sc.sourceSystem, sc.sourceKey, sc.collectorKind, now, sc.genID)
		exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
			sc.genID, sc.scopeID, now)
	}
	// Superseded generation on pagerduty scope to confirm generation fencing holds.
	exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ('gen:ops:pagerduty:old', 'scope:ops:pagerduty', 'synthetic', $1, $1, 'superseded', $1, '{}'::jsonb)`, now)

	// 1,000 padded background rows per each of the 8 LIST partitions (8,000 rows total).
	bulkLeaves := []struct {
		family, kind, scopeID, genID, sourceSystem string
	}{
		{"code", "file", "scope:ops:code", "gen:ops:code", "git"},
		{"documentation", "documentation_document", "scope:ops:docs", "gen:ops:docs", "docs"},
		{"cloud_infra", "aws_resource", "scope:ops:cloud", "gen:ops:cloud", "aws"},
		{"identity_secrets", "aws_iam_principal", "scope:ops:iam", "gen:ops:iam", "aws_iam"},
		{"kubernetes_runtime", "kubernetes_live.namespace", "scope:ops:k8s", "gen:ops:k8s", "kubernetes_live"},
		{"supply_chain", "sbom.component", "scope:ops:supply", "gen:ops:supply", "sbom"},
		{"operations", "observability.observed_target", "scope:ops:pagerduty", "gen:ops:pagerduty", "observability"},
		{"reducer_derived", "reducer_workload_identity", "scope:ops:reducer", "gen:ops:reducer", "reducer"},
	}
	for _, leaf := range bulkLeaves {
		exec(`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, schema_version, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || '-bg-' || g, $2, $3, $4, $1,
       $1 || '-bg-key-' || g, '1.0.0', $5, $1 || '-bg-sfk-' || g,
       $6, $6, FALSE,
       jsonb_build_object('seq', g, 'pad', repeat('x', 512))
FROM generate_series(1, 1000) AS g`,
			leaf.family, leaf.scopeID, leaf.genID, leaf.kind, leaf.sourceSystem, now)
	}

	type targetFact struct {
		factID, scopeID, genID, kind, family, sourceSystem, sourceRecordID string
		tombstone                                                          bool
		payload                                                            string
	}
	targets := []targetFact{
		{
			"f-inc-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident.record", "operations", "pagerduty", "INC-44C", false,
			`{"provider":"pagerduty","provider_incident_id":"INC-44C","service":{"id":"P-SVC-44C","name":"payments"},"title":"Latency spike"}`,
		},
		{
			"f-inc-1-old", "scope:ops:pagerduty", "gen:ops:pagerduty:old", "incident.record", "operations", "pagerduty", "INC-44C", false,
			`{"provider":"pagerduty","provider_incident_id":"INC-44C","service":{"id":"P-SVC-OLD"}}`,
		},
		{
			"f-inc-1-tomb", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident.record", "operations", "pagerduty", "INC-44C", true,
			`{"provider":"pagerduty","provider_incident_id":"INC-44C","service":{"id":"P-SVC-TOMB"}}`,
		},
		{
			"f-timeline-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident.lifecycle_event", "operations", "pagerduty", "LE-44C", false,
			`{"provider":"pagerduty","provider_incident_id":"INC-44C","created_at":"2026-12-18T01:00:00Z","event_type":"triggered"}`,
		},
		{
			"f-change-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "change.record", "operations", "pagerduty", "CHG-44C", false,
			`{"provider":"pagerduty","timestamp":"2026-12-18T00:30:00Z","services":[{"id":"P-SVC-44C"}]}`,
		},
		{
			"f-repo-1", "scope:ops:code", "gen:ops:code", "repository", "code", "git", "repo-44c", false,
			`{"repo_id":"repository:r_ops_44c","repo_slug":"acme/ops-service","name":"ops-service"}`,
		},
		{
			"f-wi-rec-1", "scope:ops:jira", "gen:ops:jira", "work_item.record", "operations", "jira", "10042", false,
			`{"provider":"jira_cloud","provider_work_item_id":"10042","work_item_key":"OPS-42","project_key":"OPS","project_id":"proj-44c","status_id":"st-44c","status_name":"In Progress","assignee_present":true}`,
		},
		{
			"f-wi-rec-unlinked", "scope:ops:jira", "gen:ops:jira", "work_item.record", "operations", "jira", "10099", false,
			`{"provider":"jira_cloud","provider_work_item_id":"10099","work_item_key":"OPS-99","project_key":"OPS","project_id":"proj-44c","status_id":"st-44c","status_name":"Open"}`,
		},
		{
			"f-wi-trans-1", "scope:ops:jira", "gen:ops:jira", "work_item.transition", "operations", "jira", "tr-10042", false,
			`{"provider":"jira_cloud","provider_work_item_id":"10042","work_item_key":"OPS-42","field":"status","provider_changelog_id":"cl-1"}`,
		},
		{
			"f-wi-link-1", "scope:ops:jira", "gen:ops:jira", "work_item.external_link", "operations", "jira", "rl-10042", false,
			`{"provider":"jira_cloud","provider_work_item_id":"10042","work_item_key":"OPS-42","provider_remote_link_id":"rl-10042","linked_repository_id":"repository:r_ops_44c","url_fingerprint":"fp-ops-44c"}`,
		},
		{
			"f-wi-proj-1", "scope:ops:jira", "gen:ops:jira", "work_item.project_metadata", "operations", "jira", "proj-44c", false,
			`{"provider":"jira_cloud","project_id":"proj-44c","project_key":"OPS","project_name":"Operations"}`,
		},
		{
			"f-wi-status-1", "scope:ops:jira", "gen:ops:jira", "work_item.status_metadata", "operations", "jira", "st-44c", false,
			`{"provider":"jira_cloud","status_id":"st-44c","status_name":"In Progress","status_category":"In Progress","status_category_key":"indeterminate"}`,
		},
		{
			"f-pd-applied-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident_routing.applied_pagerduty_resource", "operations", "terraform", "app-svc-44c", false,
			`{"resource_class":"service","provider_object_id":"P-SVC-44C","name_fingerprint":"fp-svc-44c"}`,
		},
		{
			"f-pd-observed-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident_routing.observed_pagerduty_service", "operations", "pagerduty", "obs-svc-44c", false,
			`{"provider_object_id":"P-SVC-44C","service_id":"P-SVC-44C","name_fingerprint":"fp-svc-44c"}`,
		},
		{
			"f-pd-warn-1", "scope:ops:pagerduty", "gen:ops:pagerduty", "incident_routing.coverage_warning", "operations", "pagerduty", "warn-44c", false,
			`{"provider_object_id":"P-SVC-44C","service_id":"P-SVC-44C","resource_class":"service","reason":"partial_permission"}`,
		},
		{
			"f-cat-oplink-1", "scope:ops:catalog", "gen:ops:catalog", "service_catalog.operational_link", "operations", "service_catalog", "oplink-44c", false,
			`{"provider":"backstage","entity_ref":"component:default/ops-service","url":"https://pagerduty.example/services/P-SVC-44C"}`,
		},
		{
			"f-corr-inc-1", "scope:ops:reducer", "gen:ops:reducer", "reducer_incident_repository_correlation", "reducer_derived", "reducer", "corr-inc-44c", false,
			`{"provider":"pagerduty","provider_service_id":"P-SVC-44C","repository_id":"repository:r_ops_44c","provenance_only":false,"outcome":"exact"}`,
		},
		{
			"f-corr-k8s-1", "scope:ops:reducer", "gen:ops:reducer", "reducer_kubernetes_correlation", "reducer_derived", "reducer", "corr-k8s-44c", false,
			`{"source_digest":"sha256:ops44cdigest","image_ref":"ghcr.io/acme/ops:v1","outcome":"exact"}`,
		},
		{
			"f-corr-cicd-1", "scope:ops:reducer", "gen:ops:reducer", "reducer_ci_cd_run_correlation", "reducer_derived", "reducer", "corr-cicd-44c", false,
			`{"image_ref":"ghcr.io/acme/ops:v1","repository_id":"repository:r_ops_44c","outcome":"exact"}`,
		},
		{
			"f-drift-ami-1", "aws:123456789012:us-east-1", "gen:ops:aws-drift", "reducer_aws_cloud_runtime_drift_finding", "reducer_derived", "reducer", "drift-ami-44c", false,
			`{"finding_kind":"launch_template_ami_regression","arn":"arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0","evidence":[{"key":"regression_reason","value":"older_ami_creation_date"},{"key":"prior_ami_id","value":"ami-0new"},{"key":"current_ami_id","value":"ami-0old"},{"key":"linked_git_repo_id","value":"repository:r_ops_44c"}]}`,
		},
	}
	for _, f := range targets {
		exec(`
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, schema_version, source_system, source_record_id, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, $5, $1, '1.0.0', $6, $7, $1, $8, $8, $9, $10::jsonb)`,
			f.factID, f.scopeID, f.genID, f.kind, f.family, f.sourceSystem, f.sourceRecordID, now, f.tombstone, f.payload)
	}

	exec(`
INSERT INTO webhook_refresh_triggers (trigger_id, delivery_key, refresh_key, provider, event_kind, decision,
  delivery_id, repository_external_id, repository_full_name, default_branch, ref, target_sha,
  pull_request_number, pull_request_url, pull_request_title, status, received_at, updated_at)
VALUES ('trg-ops-44c', 'del-ops-44c', 'ref-ops-44c', 'github', 'pull_request_merged', 'accepted',
  'del-ops-44c', 'ext-ops-44c', 'acme/ops-service', 'main', 'refs/heads/main', 'deadbeef44c',
  '44', 'https://github.com/acme/ops-service/pull/44', 'Ops PR 44C', 'queued', $1, $1)`, now)

	for _, tbl := range []string{"fact_records", "ingestion_scopes", "scope_generations", "webhook_refresh_triggers"} {
		exec("ANALYZE " + tbl)
	}
}

func TestOperationsSupportDomainFamilyPartitionPruningLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)

	var relkind string
	if err := database.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass('fact_records')`).Scan(&relkind); err != nil {
		t.Fatalf("check fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (post-524 LIST partitioned)", relkind)
	}
	var childCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_inherits WHERE inhparent = to_regclass('fact_records')`).Scan(&childCount); err != nil {
		t.Fatalf("count fact_records child partitions: %v", err)
	}
	if childCount != 8 {
		t.Fatalf("fact_records child partitions = %d, want 8", childCount)
	}

	now := time.Date(2026, time.December, 18, 2, 0, 0, 0, time.UTC)
	seedOperationsPruningCorpus(t, ctx, database, now)

	var totalRows int64
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records`).Scan(&totalRows); err != nil {
		t.Fatalf("count fact_records rows: %v", err)
	}
	if totalRows < 8000 {
		t.Fatalf("fact_records seeded rows = %d, want >= 8000", totalRows)
	}
	t.Logf("SEEDED partitioned fact_records rows=%d across %d leaves", totalRows, childCount)

	// Capture exact shipped SQL + args through production Go readers for
	// unexported/dynamically-built statements so zero SQL is duplicated.
	sqldb := storagepostgres.SQLDB{DB: database}

	authCap := &opsPruningCaptureQueryer{inner: sqldb}
	authRepos, err := incidentstore.NewPostgresIncidentRepositoryAuthorizerWithReadStore(authCap).
		ResolveDurableIncidentRepositories(ctx, "pagerduty", "INC-44C", "")
	if err != nil || !slices.Equal(authRepos, []string{"repository:r_ops_44c"}) {
		t.Fatalf("authorizer ResolveDurableIncidentRepositories = (%v, %v), want [repository:r_ops_44c]", authRepos, err)
	}

	wiCap := &opsPruningCaptureQueryer{inner: sqldb}
	wiPage, err := workitem.NewPostgresEvidenceStoreWithReadStore(wiCap).ListWorkItemEvidence(ctx, workitem.EvidenceFilter{
		ScopeID:     "scope:ops:jira",
		WorkItemKey: "OPS-42",
		Limit:       10,
	})
	if err != nil || len(wiPage.Rows) == 0 {
		t.Fatalf("workitem ListWorkItemEvidence = (rows=%d, err=%v), want >=1 row", len(wiPage.Rows), err)
	}

	progWICap := &opsPruningCaptureQueryer{inner: sqldb}
	progItems, err := progress.NewPostgresWorkItemReader(progWICap).ListWorkItems(ctx, remediation.WorkItemFilter{
		ScopeIDs:   []string{"scope:ops:jira"},
		ProjectKey: "OPS",
		Limit:      10,
	})
	if err != nil || len(progItems) == 0 || len(progWICap.calls) != 3 {
		t.Fatalf("progress ListWorkItems = (items=%d, calls=%d, err=%v), want >=1 item and 3 SQL calls", len(progItems), len(progWICap.calls), err)
	}

	progRegrCap := &opsPruningCaptureQueryer{inner: sqldb}
	progRegs, err := progress.NewPostgresRegressionReader(progRegrCap).ListAMIRegressions(ctx, remediation.RegressionFilter{
		AccountID: "123456789012",
		Region:    "us-east-1",
		Limit:     10,
	})
	if err != nil || len(progRegs) == 0 || len(progRegrCap.calls) != 1 {
		t.Fatalf("progress ListAMIRegressions = (regs=%d, calls=%d, err=%v), want >=1 reg and 1 SQL call", len(progRegs), len(progRegrCap.calls), err)
	}

	jiraIssueSQL, jiraIssueArgs := support.JiraIssueLinkSQL("repository:r_ops_44c", 10)
	routingSQL, routingArgs := support.IncidentRoutingSQL("repository:r_ops_44c", 10)
	storyLinkSQL, storyLinkArgs := buildServiceStoryTargetSupportSQL(serviceStoryTargetSupportFilter{
		Repository: "repository:r_ops_44c",
		TargetKind: "repository",
		TargetID:   "repository:r_ops_44c",
		Limit:      10,
	})
	storySourceOnlySQL, storySourceOnlyArgs := buildServiceStoryTargetSupportSourceOnlySQL(serviceStoryTargetSupportFactKinds())

	repoGrant := array.Of([]string{"repository:r_ops_44c"})
	scopeGrant := array.Of([]string{"scope:ops:code"})
	emptyGrant := array.Of([]string(nil))

	type proofCase struct {
		name           string
		query          string
		args           []any
		wantLeaves     []string
		requireIndexes []string
	}
	cases := []proofCase{
		{
			name:       "incident_list",
			query:      incidentsql.ListIncidentsQuery,
			args:       []any{"pagerduty", "INC-44C", "", 10},
			wantLeaves: []string{"fact_records_operations"},
			requireIndexes: []string{
				"fact_records_incident_context_record_lookup_idx",
				"fact_records_incident_context_record_source_record_idx",
			},
		},
		{
			name:           "incident_timeline",
			query:          incidentsql.ListTimelineQuery,
			args:           []any{"INC-44C", "scope:ops:pagerduty", "gen:ops:pagerduty", 10},
			wantLeaves:     []string{"fact_records_operations"},
			requireIndexes: []string{"fact_records_incident_context_timeline_lookup_idx"},
		},
		{
			name:       "incident_change_candidates",
			query:      incidentsql.ListChangeCandidatesQuery,
			args:       []any{"P-SVC-44C", "scope:ops:pagerduty", "gen:ops:pagerduty", nil, nil, 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_pull_requests_by_commit",
			query:      incidentsql.ListPullRequestsByCommitQuery,
			args:       []any{"deadbeef44c", 10, repoGrant, scopeGrant},
			wantLeaves: []string{"fact_records_code"},
		},
		{
			name:       "incident_work_items_by_key",
			query:      incidentsql.ListWorkItemRecordsByKeyQuery,
			args:       []any{"OPS-42", 10, repoGrant, emptyGrant},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_work_item_project_meta",
			query:      incidentsql.ListWorkItemProjectMetadataByIDQuery,
			args:       []any{"proj-44c", 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_work_item_status_meta",
			query:      incidentsql.ListWorkItemStatusMetadataByIDQuery,
			args:       []any{"st-44c", 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_applied_routing",
			query:      incidentsql.ListAppliedPagerDutyRoutingQuery,
			args:       []any{"P-SVC-44C", "", 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_observed_routing",
			query:      incidentsql.ListObservedPagerDutyRoutingQuery,
			args:       []any{"P-SVC-44C", "", 10, ""},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_routing_warnings",
			query:      incidentsql.ListRoutingCoverageWarningsQuery,
			args:       []any{"scope:ops:pagerduty", "P-SVC-44C", 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_service_catalog_oplinks",
			query:      incidentsql.ListServiceCatalogOperationalLinksQuery,
			args:       []any{"https://pagerduty.example/services/P-SVC-44C", 10},
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "incident_k8s_correlations",
			query:      incidentsql.ListKubernetesCorrelationsByImageQuery,
			args:       []any{"sha256:ops44cdigest", "", 10, emptyGrant, emptyGrant},
			wantLeaves: []string{"fact_records_reducer_derived"},
		},
		{
			name:       "incident_cicd_correlations",
			query:      incidentsql.ListCICDRunCorrelationsByImageRefQuery,
			args:       []any{"ghcr.io/acme/ops:v1", 10, emptyGrant, emptyGrant},
			wantLeaves: []string{"fact_records_reducer_derived"},
		},
		{
			name:       "incident_authorizer",
			query:      authCap.calls[0].query,
			args:       authCap.calls[0].args,
			wantLeaves: []string{"fact_records_operations", "fact_records_reducer_derived"},
			requireIndexes: []string{
				"fact_records_incident_context_record_lookup_idx",
				"fact_records_incident_repository_correlation_service_idx",
			},
		},
		{
			name:       "workitem_evidence",
			query:      wiCap.calls[0].query,
			args:       wiCap.calls[0].args,
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "support_jira_issue_link",
			query:      jiraIssueSQL,
			args:       jiraIssueArgs,
			wantLeaves: []string{"fact_records_operations"},
			requireIndexes: []string{
				"fact_records_story_support_issue_idx",
				"fact_records_story_support_link_repo_idx",
			},
		},
		{
			name:       "support_incident_routing",
			query:      routingSQL,
			args:       routingArgs,
			wantLeaves: []string{"fact_records_operations", "fact_records_reducer_derived"},
			requireIndexes: []string{
				"fact_records_incident_repository_correlation_service_idx",
				"fact_records_incident_routing_applied_service_idx",
				"fact_records_incident_routing_observed_service_idx",
			},
		},
		{
			name:       "progress_work_item_records",
			query:      progWICap.calls[0].query,
			args:       progWICap.calls[0].args,
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "progress_work_item_status_meta",
			query:      progWICap.calls[1].query,
			args:       progWICap.calls[1].args,
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "progress_work_item_external_links",
			query:      progWICap.calls[2].query,
			args:       progWICap.calls[2].args,
			wantLeaves: []string{"fact_records_operations"},
		},
		{
			name:       "progress_ami_regressions",
			query:      progRegrCap.calls[0].query,
			args:       progRegrCap.calls[0].args,
			wantLeaves: []string{"fact_records_reducer_derived"},
		},
		{
			name:           "story_target_support_link",
			query:          storyLinkSQL,
			args:           storyLinkArgs,
			wantLeaves:     []string{"fact_records_operations"},
			requireIndexes: []string{"fact_records_story_support_link_repo_idx"},
		},
		{
			name:       "story_target_support_source_only",
			query:      storySourceOnlySQL,
			args:       storySourceOnlyArgs,
			wantLeaves: []string{"fact_records_operations", "fact_records_reducer_derived"},
			requireIndexes: []string{
				"fact_records_incident_repository_correlation_service_idx",
				"fact_records_story_support_kinds_idx",
				"fact_records_story_support_link_repo_idx",
			},
		},
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeSQL := stripOpsDomainFamilyPredicates(tc.query)
			if beforeSQL == tc.query {
				t.Fatalf("%s: shipped query has no strippable domain_family predicate", tc.name)
			}
			rows := assertOpsBidirectionalParity(t, ctx, database, tc.name, beforeSQL, tc.query, tc.args)

			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				before := explainOpsPreparedPlan(t, ctx, conn, fmt.Sprintf("ops_before_%d", i), mode, beforeSQL, tc.args)
				after := explainOpsPreparedPlan(t, ctx, conn, fmt.Sprintf("ops_after_%d", i), mode, tc.query, tc.args)
				t.Logf("%-34s %-18s | leaves: %d->%d %v | shared_hit: %d->%d | exec_ms: %.3f->%.3f | idx=%v | rows=%d",
					tc.name, mode, len(before.Leaves), len(after.Leaves), after.Leaves,
					before.RootSharedHit, after.RootSharedHit,
					before.ExecutionMS, after.ExecutionMS, after.Indexes, rows)

				if !slices.Equal(after.Leaves, tc.wantLeaves) {
					t.Errorf("%s %s AFTER leaves = %v, want %v", tc.name, mode, after.Leaves, tc.wantLeaves)
				}
				if len(before.Leaves) <= len(after.Leaves) {
					t.Errorf("%s %s BEFORE leaves = %d (%v), want strictly more than AFTER %d (%v)",
						tc.name, mode, len(before.Leaves), before.Leaves, len(after.Leaves), after.Leaves)
				}
				if after.RootSharedHit >= before.RootSharedHit {
					t.Errorf("%s %s AFTER root_shared_hit = %d, want strictly less than BEFORE %d",
						tc.name, mode, after.RootSharedHit, before.RootSharedHit)
				}
				for _, wantIdx := range tc.requireIndexes {
					if !slices.Contains(after.Indexes, wantIdx) {
						t.Errorf("%s %s expected partial index %q in plan, got indexes %v",
							tc.name, mode, wantIdx, after.Indexes)
					}
				}
			}
		})
	}

	// Least-privilege column-grant probe: prove all 23 pruned queries fail closed
	// with SQLSTATE 42501 under a column-restricted role lacking domain_family,
	// and succeed once SELECT (domain_family) is granted.
	t.Run("least_privilege_domain_family_grant_fail_closed", func(t *testing.T) {
		roleName := fmt.Sprintf("ops_pruning_probe_%d", time.Now().UnixNano())
		if _, err := database.ExecContext(ctx, fmt.Sprintf(`CREATE ROLE %s NOLOGIN`, roleName)); err != nil {
			t.Fatalf("create role %s: %v", roleName, err)
		}
		t.Cleanup(func() {
			_, _ = database.ExecContext(context.Background(), fmt.Sprintf(`REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA public FROM %s`, roleName))
			_, _ = database.ExecContext(context.Background(), fmt.Sprintf(`REVOKE USAGE ON SCHEMA public FROM %s`, roleName))
			_, _ = database.ExecContext(context.Background(), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, roleName))
		})
		var nonFamilyCols []string
		colRows, err := database.QueryContext(ctx, `
SELECT a.attname
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relname = 'fact_records'
  AND a.attnum > 0 AND NOT a.attisdropped AND a.attname <> 'domain_family'
ORDER BY a.attnum`)
		if err != nil {
			t.Fatalf("query fact_records columns: %v", err)
		}
		for colRows.Next() {
			var col string
			if err := colRows.Scan(&col); err != nil {
				_ = colRows.Close()
				t.Fatalf("scan column: %v", err)
			}
			nonFamilyCols = append(nonFamilyCols, col)
		}
		_ = colRows.Close()
		if err := colRows.Err(); err != nil || len(nonFamilyCols) == 0 {
			t.Fatalf("fact_records non-family columns = %v, err = %v", nonFamilyCols, err)
		}

		for _, stmt := range []string{
			fmt.Sprintf(`GRANT USAGE ON SCHEMA public TO %s`, roleName),
			fmt.Sprintf(`GRANT SELECT ON ALL TABLES IN SCHEMA public TO %s`, roleName),
			fmt.Sprintf(`REVOKE SELECT ON public.fact_records FROM %s`, roleName),
			fmt.Sprintf(`GRANT SELECT (%s) ON public.fact_records TO %s`, strings.Join(nonFamilyCols, ", "), roleName),
		} {
			if _, err := database.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("grant setup %q: %v", stmt, err)
			}
		}

		execAsRole := func(query string, args []any) error {
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`SET LOCAL ROLE %s`, roleName)); err != nil {
				return err
			}
			rows, err := tx.QueryContext(ctx, query, args...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
			}
			return rows.Err()
		}

		for _, tc := range cases {
			err := execAsRole(tc.query, tc.args)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("%s without SELECT (domain_family): err = %v, want SQLSTATE 42501", tc.name, err)
			}
		}

		if _, err := database.ExecContext(ctx, fmt.Sprintf(`GRANT SELECT (domain_family) ON public.fact_records TO %s`, roleName)); err != nil {
			t.Fatalf("grant domain_family: %v", err)
		}
		for _, tc := range cases {
			if err := execAsRole(tc.query, tc.args); err != nil {
				t.Fatalf("%s with SELECT (domain_family): unexpected error: %v", tc.name, err)
			}
		}
	})
}
