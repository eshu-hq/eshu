// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type awsWarningExplainPlanNode struct {
	NodeType            string                      `json:"Node Type"`
	RelationName        string                      `json:"Relation Name"`
	IndexName           string                      `json:"Index Name"`
	IndexCond           string                      `json:"Index Cond"`
	Filter              string                      `json:"Filter"`
	ActualRows          float64                     `json:"Actual Rows"`
	ActualLoops         float64                     `json:"Actual Loops"`
	RowsRemovedByFilter float64                     `json:"Rows Removed by Filter"`
	SharedHitBlocks     int64                       `json:"Shared Hit Blocks"`
	SharedReadBlocks    int64                       `json:"Shared Read Blocks"`
	Plans               []awsWarningExplainPlanNode `json:"Plans"`
}

type awsWarningExplainResult struct {
	Plan          awsWarningExplainPlanNode
	PlanningTime  float64
	ExecutionTime float64
	RawJSON       string
}

func (n awsWarningExplainPlanNode) walk(visit func(awsWarningExplainPlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

func openAWSCloudWarningLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "aws_cloud_status_warn", applyAWSCloudWarningLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func applyAWSCloudWarningLiveSchema(ctx context.Context, database *sql.DB) error {
	want := []string{
		"001_ingestion_scopes.sql",
		"002_scope_generations.sql",
		"003_fact_records.sql",
		"005_fact_work_items.sql",
		"019_aws_scan_status.sql",
		"099_fact_records_keyset_index.sql",
		"506_fact_records_domain_family_additive.sql",
		"509_fact_domain_family_cloudtrail_activity_summary.sql",
	}
	byBase := make(map[string]migrations.Definition, len(want))
	for _, def := range migrations.BootstrapDefinitions() {
		byBase[path.Base(def.Path)] = def
	}
	for _, name := range want {
		def, ok := byBase[name]
		if !ok {
			return fmt.Errorf("required migration %s not found in BootstrapDefinitions()", name)
		}
		if _, err := database.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

func explainPreparedPlanMode(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	planMode string,
	query string,
	execArgsSQL string,
) awsWarningExplainResult {
	t.Helper()

	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("PREPARE %s (%s) failed: %v\nquery:\n%s", stmtName, planMode, err, query)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
	}()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("SET plan_cache_mode = %s failed: %v", planMode, err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "RESET plan_cache_mode")
	}()

	explainSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE " + stmtName + "(" + execArgsSQL + ")"
	var raw string
	if err := conn.QueryRowContext(ctx, explainSQL).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN ANALYZE %s (%s) failed: %v\nstmt:\n%s", stmtName, planMode, err, explainSQL)
	}
	var payload []struct {
		Plan          awsWarningExplainPlanNode `json:"Plan"`
		PlanningTime  float64                   `json:"Planning Time"`
		ExecutionTime float64                   `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("decode EXPLAIN payload failed (err=%v): %s", err, raw)
	}
	t.Logf("%s [%s] planning=%.3fms execution=%.3fms\nEXPLAIN JSON:\n%s",
		stmtName, planMode, payload[0].PlanningTime, payload[0].ExecutionTime, raw)
	return awsWarningExplainResult{
		Plan:          payload[0].Plan,
		PlanningTime:  payload[0].PlanningTime,
		ExecutionTime: payload[0].ExecutionTime,
		RawJSON:       raw,
	}
}

func assertFactRecordsWarningPlan(
	t *testing.T,
	res awsWarningExplainResult,
	label string,
	maxLateralLoops float64,
	maxRowsRemovedPerLoop float64,
) {
	t.Helper()
	sawFactScan := false
	sawWarningSeekIndex := false
	res.Plan.walk(func(node awsWarningExplainPlanNode) {
		if node.RelationName == "fact_work_items" && node.ActualLoops > maxLateralLoops {
			t.Errorf("%s fact_work_items probe Actual Loops = %.0f, want <= %.0f (LATERAL ran before LIMIT)", label, node.ActualLoops, maxLateralLoops)
		}
		if node.RelationName != "fact_records" {
			return
		}
		sawFactScan = true
		if node.NodeType == "Seq Scan" {
			t.Errorf("%s planned a Seq Scan on fact_records (index=%q); expected fact_records_scope_generation_idx or fact_records_collector_status_active_idx", label, node.IndexName)
			return
		}
		if !strings.Contains(node.NodeType, "Index") {
			t.Errorf("%s used non-index scan %q on fact_records", label, node.NodeType)
			return
		}
		switch node.IndexName {
		case "fact_records_scope_generation_idx", "fact_records_collector_status_active_idx":
			sawWarningSeekIndex = true
		default:
			t.Errorf("%s used index %q on fact_records; want fact_records_scope_generation_idx or fact_records_collector_status_active_idx (NOT fact_records_scope_generation_keyset_idx)", label, node.IndexName)
		}
		if !strings.Contains(node.IndexCond, "fact_kind") {
			t.Errorf("%s index %q missing fact_kind in Index Cond (%q)", label, node.IndexName, node.IndexCond)
		}
		if node.ActualLoops > maxLateralLoops {
			t.Errorf("%s fact_records probe Actual Loops = %.0f, want <= %.0f (LATERAL ran before LIMIT)", label, node.ActualLoops, maxLateralLoops)
		}
		if node.RowsRemovedByFilter > maxRowsRemovedPerLoop {
			t.Errorf("%s fact_records Rows Removed by Filter = %.2f, want <= %.2f (scanning non-warning facts)", label, node.RowsRemovedByFilter, maxRowsRemovedPerLoop)
		}
	})
	if !sawFactScan || !sawWarningSeekIndex {
		t.Errorf("%s expected warning-seeking index scan on fact_records (sawFactScan=%t sawWarningSeekIndex=%t)", label, sawFactScan, sawWarningSeekIndex)
	}
	if res.ExecutionTime >= 50.0 {
		t.Errorf("%s Execution Time = %.3f ms, want < 50.0 ms", label, res.ExecutionTime)
	}
}

func TestAWSCloudStatusAndLifecycleWarningReadbackExplainLive(t *testing.T) {
	ctx, database := openAWSCloudWarningLiveDB(t)

	exec := func(label, q string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	// Seed a production-shaped fixture:
	// - 40 background scopes x 260 non-warning aws_resource facts = 10,400 facts
	// - 1 large hot target generation with 10,000 non-warning aws_resource facts
	//   + 5 aws_warning facts (4 active, one of them a posture cut, + 1 tombstoned)
	// - 84 aws_scan_status rows (> Limit=50) spanning background and target scopes
	exec("background scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT
			'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws', 'account', 'aws',
			'99990000' || lpad(i::text, 4, '0'), 'aws', 'p' || (i % 8),
			now() - interval '1 hour', now() - interval '1 hour', 'active',
			'gen-bg-' || i, '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec("background generations", `
		INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
		)
		SELECT
			'gen-bg-' || i, 'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'scheduled', now() - (i || ' minutes')::interval, now() - (i || ' minutes')::interval, 'completed', '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec("background work items", `
		INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain, status,
			attempt_count, created_at, updated_at
		)
		SELECT
			'wi-bg-' || i,
			'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-bg-' || i, 'reducer', 'aws_cloud_runtime_drift', 'succeeded',
			1, now() - (i || ' minutes')::interval, now() - (i || ' minutes')::interval
		FROM generate_series(1, 40) AS i
	`)
	exec("background fact_records (10,400 non-warning rows)", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'fact-bg-' || i || '-' || f,
			'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-bg-' || i, 'aws_resource', 'sfk-bg-' || i || '-' || f,
			'aws', 'src-bg-' || i || '-' || f,
			now() - interval '1 hour', now() - interval '1 hour', FALSE, '{}'::jsonb, fact_domain_family('aws_resource')
		FROM generate_series(1, 40) AS i
		CROSS JOIN generate_series(1, 260) AS f
	`)
	exec("background aws_scan_status rows (80 rows across two collector prefixes)", `
		INSERT INTO aws_scan_status (
			collector_instance_id, account_id, region, service_kind,
			scope_id, generation_id, status, commit_status, updated_at
		)
		SELECT
			CASE WHEN i <= 20 THEN 'collector-aws-bg' ELSE 'collector-aws-zbg' END,
			'99990000' || lpad(i::text, 4, '0'),
			'us-east-1',
			svc,
			'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-bg-' || i,
			'succeeded',
			'committed',
			now() - (i || ' minutes')::interval
		FROM generate_series(1, 40) AS i
		CROSS JOIN (VALUES ('ec2'), ('rds')) AS s(svc)
	`)

	const targetScope = "aws:123456789012:us-east-1:aws"
	const targetGen = "gen-live-warn-1"

	exec("target scope", fmt.Sprintf(`
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		) VALUES (
			'%s', 'account', 'aws', '123456789012', 'aws',
			'p0', now(), now(), 'active', '%s', '{}'::jsonb
		)
	`, targetScope, targetGen))
	exec("target generation", fmt.Sprintf(`
		INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status, payload
		) VALUES (
			'%s', '%s', 'scheduled', 'fresh', now(), now(), 'completed', '{}'::jsonb
		)
	`, targetGen, targetScope))
	exec("target work item", fmt.Sprintf(`
		INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain, status,
			attempt_count, created_at, updated_at
		) VALUES (
			'wi-live-1', '%s', '%s', 'reducer', 'aws_cloud_runtime_drift', 'succeeded',
			1, now(), now()
		)
	`, targetScope, targetGen))

	exec("aws_scan_status rows sharing scope and generation", fmt.Sprintf(`
		INSERT INTO aws_scan_status (
			collector_instance_id, account_id, region, service_kind,
			scope_id, generation_id, status, commit_status, updated_at
		) VALUES
			('collector-aws-live', '123456789012', 'us-east-1', 'iam', '%s', '%s', 'succeeded', 'committed', now()),
			('collector-aws-live', '123456789012', 'us-east-1', 'ec2', '%s', '%s', 'succeeded', 'committed', now()),
			('collector-aws-live', '123456789012', 'us-east-1', 'eks', '%s', '%s', 'succeeded', 'committed', now()),
			('collector-aws-live', '123456789012', 'us-east-1', 's3',  '%s', '%s', 'succeeded', 'committed', now()),
			('collector-aws-live', '123456789012', 'us-east-1', 'inspector2', '%s', '%s', 'succeeded', 'committed', now())
	`, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen))

	exec("target non-warning fact_records (10,000 rows in hot generation)", fmt.Sprintf(`
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'fact-hot-' || f,
			'%s', '%s', 'aws_resource', 'sfk-hot-' || f,
			'aws', 'src-hot-' || f,
			now(), now(), FALSE, '{}'::jsonb, fact_domain_family('aws_resource')
		FROM generate_series(1, 10000) AS f
	`, targetScope, targetGen))

	exec("aws_warning facts including tombstoned s3", fmt.Sprintf(`
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		) VALUES
			('warn-iam-denied', '%s', '%s', 'aws_warning', 'w-iam', 'aws', 'w-iam', now(), now(), FALSE,
			 '{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"}'::jsonb, fact_domain_family('aws_warning')),
			('warn-ec2-throttled', '%s', '%s', 'aws_warning', 'w-ec2', 'aws', 'w-ec2', now(), now(), FALSE,
			 '{"warning_kind":"loader_failed","error_class":"throttled","service_kind":"ec2"}'::jsonb, fact_domain_family('aws_warning')),
			('warn-eks-notfound', '%s', '%s', 'aws_warning', 'w-eks', 'aws', 'w-eks', now(), now(), FALSE,
			 '{"warning_kind":"loader_failed","error_class":"not_found","service_kind":"eks"}'::jsonb, fact_domain_family('aws_warning')),
			('warn-s3-tombstone', '%s', '%s', 'aws_warning', 'w-s3-tomb', 'aws', 'w-s3-tomb', now(), now(), TRUE,
			 '{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"s3"}'::jsonb, fact_domain_family('aws_warning')),
			('warn-insp-posture', '%s', '%s', 'aws_warning', 'w-insp', 'aws', 'w-insp', now(), now(), FALSE,
			 '{"warning_kind":"loader_failed","error_class":"network_timeout","service_kind":"inspector2","attributes":{"effect":"posture-truncated"}}'::jsonb, fact_domain_family('aws_warning'))
	`, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen))

	exec("VACUUM ANALYZE", `VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records, fact_work_items, aws_scan_status`)

	statuses, truncated, err := readAWSCloudScanStatuses(ctx, SQLDB{DB: database})
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses() error = %v", err)
	}
	if truncated {
		t.Fatal("truncated = true, want false")
	}
	bySvc := map[string]cloud.AWSScanStatus{}
	for _, row := range statuses {
		if row.CollectorInstanceID == "collector-aws-live" {
			bySvc[row.ServiceKind] = row
		}
	}
	if got := bySvc["iam"]; got.WarningCount != 1 || !reflect.DeepEqual(got.DeniedServices, []string{"iam"}) || len(got.SkippedServices) != 0 {
		t.Fatalf("iam scan status unexpected: %+v", got)
	}
	if got := bySvc["ec2"]; got.WarningCount != 1 || !reflect.DeepEqual(got.SkippedServices, []string{"ec2"}) || len(got.DeniedServices) != 0 {
		t.Fatalf("ec2 scan status unexpected: %+v", got)
	}
	if got := bySvc["eks"]; got.WarningCount != 1 || !reflect.DeepEqual(got.SkippedServices, []string{"eks"}) || len(got.DeniedServices) != 0 {
		t.Fatalf("eks scan status unexpected: %+v", got)
	}
	if got := bySvc["s3"]; got.WarningCount != 0 || len(got.DeniedServices) != 0 || len(got.SkippedServices) != 0 {
		t.Fatalf("s3 scan status with tombstoned warning unexpected: %+v", got)
	}
	if got := bySvc["inspector2"]; got.WarningCount != 1 || len(got.DeniedServices) != 0 || len(got.SkippedServices) != 0 {
		t.Fatalf("inspector2 scan status with a posture cut unexpected: %+v", got)
	}

	page, err := NewStatusStore(SQLDB{DB: database}).ListGenerationLifecycle(ctx, generation.LifecycleFilter{
		ScopeID: targetScope,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle() error = %v", err)
	}
	if len(page.Records) != 1 {
		t.Fatalf("lifecycle records = %d, want 1", len(page.Records))
	}
	rec := page.Records[0]
	if rec.WarningCount != 4 || !reflect.DeepEqual(rec.DeniedServices, []string{"iam"}) || !reflect.DeepEqual(rec.SkippedServices, []string{"ec2", "eks"}) {
		t.Fatalf("lifecycle warning rollup unexpected: %+v", rec)
	}

	unfilteredPage, err := NewStatusStore(SQLDB{DB: database}).ListGenerationLifecycle(ctx, generation.LifecycleFilter{
		Limit: 20,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle(unfiltered) error = %v", err)
	}
	if len(unfilteredPage.Records) != 20 || !unfilteredPage.Truncated {
		t.Fatalf("unfiltered lifecycle records=%d truncated=%t, want 20/true", len(unfilteredPage.Records), unfilteredPage.Truncated)
	}
	if unfilteredPage.Records[0].ScopeID != targetScope || unfilteredPage.Records[0].WarningCount != 4 {
		t.Fatalf("unfiltered first row = %+v, want target hot generation with WarningCount=4", unfilteredPage.Records[0])
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("database.Conn() error = %v", err)
	}
	defer func() { _ = conn.Close() }()

	for _, mode := range []string{"auto", "force_generic_plan"} {
		unfilteredRes := explainPreparedPlanMode(
			t, ctx, conn, "lifecycle_unfiltered_"+mode, mode, listGenerationLifecycleQuery,
			`'', '', '', '', '', '', 20, false, '{}'::text[], '{}'::text[]`,
		)
		assertFactRecordsWarningPlan(t, unfilteredRes, "listGenerationLifecycleQuery unfiltered ["+mode+"]", 20, 1)

		scopedArgs := fmt.Sprintf(`'%s', '', '', '', '', '', 50, false, '{}'::text[], '{}'::text[]`, targetScope)
		scopedRes := explainPreparedPlanMode(
			t, ctx, conn, "lifecycle_scoped_"+mode, mode, listGenerationLifecycleQuery,
			scopedArgs,
		)
		assertFactRecordsWarningPlan(t, scopedRes, "listGenerationLifecycleQuery scoped ["+mode+"]", 1, 1)

		scanRes := explainPreparedPlanMode(
			t, ctx, conn, "aws_scan_status_"+mode, mode, awsCloudScanStatusQuery,
			`50`,
		)
		assertFactRecordsWarningPlan(t, scanRes, "awsCloudScanStatusQuery ["+mode+"]", 50, 5)
	}

	// Prove per-row aws_warning LATERAL truncation on a warning-heavy generation
	// (300 active aws_warning facts > awsWarningPerRowLimit=256) across both
	// ListGenerationLifecycle and readAWSCloudScanStatuses on live PG18.
	const heavyScope = "aws:123456789012:us-west-2:aws"
	const heavyGen = "gen-live-warn-heavy-1"
	exec("heavy warning scope", fmt.Sprintf(`
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		) VALUES (
			'%s', 'account', 'aws', '123456789012', 'aws',
			'p1', now() - interval '30 seconds', now() - interval '30 seconds', 'active', '%s', '{}'::jsonb
		)
	`, heavyScope, heavyGen))
	exec("heavy warning generation", fmt.Sprintf(`
		INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, freshness_hint, observed_at, ingested_at, status, payload
		) VALUES (
			'%s', '%s', 'scheduled', 'fresh', now() - interval '30 seconds', now() - interval '30 seconds', 'completed', '{}'::jsonb
		)
	`, heavyGen, heavyScope))
	exec("heavy warning aws_scan_status", fmt.Sprintf(`
		INSERT INTO aws_scan_status (
			collector_instance_id, account_id, region, service_kind,
			scope_id, generation_id, status, commit_status, updated_at
		) VALUES (
			'collector-aws-heavy', '123456789012', 'us-west-2', 'iam', '%s', '%s', 'succeeded', 'committed', now()
		)
	`, heavyScope, heavyGen))
	exec("300 active aws_warning facts (> 256 cap)", fmt.Sprintf(`
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'warn-heavy-' || lpad(w::text, 4, '0'),
			'%s', '%s', 'aws_warning', 'w-heavy-' || w,
			'aws', 'w-heavy-' || w,
			now() - (w || ' milliseconds')::interval, now(), FALSE,
			'{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"}'::jsonb, fact_domain_family('aws_warning')
		FROM generate_series(1, 300) AS w
	`, heavyScope, heavyGen))

	heavyPage, err := NewStatusStore(SQLDB{DB: database}).ListGenerationLifecycle(ctx, generation.LifecycleFilter{
		ScopeID: heavyScope,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("ListGenerationLifecycle(heavy) error = %v", err)
	}
	if len(heavyPage.Records) != 1 || heavyPage.Records[0].WarningCount != awsWarningPerRowLimit || !heavyPage.Records[0].WarningsTruncated {
		t.Fatalf("heavy lifecycle record = %+v, want WarningCount=%d WarningsTruncated=true", heavyPage.Records, awsWarningPerRowLimit)
	}
	heavyStatuses, _, err := readAWSCloudScanStatuses(ctx, SQLDB{DB: database})
	if err != nil {
		t.Fatalf("readAWSCloudScanStatuses(heavy) error = %v", err)
	}
	foundHeavy := false
	for _, row := range heavyStatuses {
		if row.CollectorInstanceID == "collector-aws-heavy" {
			foundHeavy = true
			if row.FactWarningCount != awsWarningPerRowLimit || row.WarningCount != awsWarningPerRowLimit || !row.WarningsTruncated {
				t.Fatalf("heavy scan status = %+v, want count=%d WarningsTruncated=true", row, awsWarningPerRowLimit)
			}
		}
	}
	if !foundHeavy {
		t.Fatal("missing collector-aws-heavy row from readAWSCloudScanStatuses")
	}
}
