// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12304 isolated PostgreSQL 18 proof for awsCloudScanStatusQuery and listGenerationLifecycleQuery LEFT JOIN LATERAL aws_warning aggregation (per-service attribution, loader_failed mapping, tombstone exclusion) and EXPLAIN ANALYZE BUFFERS index scan plan over fact_records_scope_generation_idx; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN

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
	NodeType     string                      `json:"Node Type"`
	RelationName string                      `json:"Relation Name"`
	IndexName    string                      `json:"Index Name"`
	Plans        []awsWarningExplainPlanNode `json:"Plans"`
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

func explainStatementPlan(t *testing.T, ctx context.Context, database *sql.DB, stmt string, args ...any) awsWarningExplainPlanNode {
	t.Helper()
	explainSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + stmt
	var raw string
	if err := database.QueryRowContext(ctx, explainSQL, args...).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN ANALYZE failed: %v\nquery:\n%s", err, stmt)
	}
	var payload []struct {
		Plan awsWarningExplainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("decode EXPLAIN payload failed (err=%v): %s", err, raw)
	}
	t.Logf("EXPLAIN JSON:\n%s", raw)
	return payload[0].Plan
}

func assertNoFactRecordsSeqScan(t *testing.T, root awsWarningExplainPlanNode, label string) {
	t.Helper()
	sawFactScan := false
	sawFactIndex := false
	root.walk(func(node awsWarningExplainPlanNode) {
		if node.RelationName != "fact_records" {
			return
		}
		sawFactScan = true
		if node.NodeType == "Seq Scan" {
			t.Fatalf("%s planned a Seq Scan on fact_records (index=%q); expected index scan on fact_records_scope_generation_idx", label, node.IndexName)
		}
		if strings.Contains(node.NodeType, "Index") {
			sawFactIndex = true
		}
	})
	if !sawFactScan || !sawFactIndex {
		t.Fatalf("%s expected an index scan on fact_records (sawFactScan=%t sawFactIndex=%t)", label, sawFactScan, sawFactIndex)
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

	// Seed 40 background scopes and 2,000 non-warning fact_records rows so
	// PostgreSQL chooses index probes over fact_records rather than tiny-table seq scans.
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
			'scheduled', now() - interval '1 hour', now() - interval '1 hour', 'completed', '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec("background fact_records", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact-bg-' || i || '-' || f,
			'aws:99990000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-bg-' || i, 'aws_resource', 'sfk-bg-' || i || '-' || f,
			'aws', 'src-bg-' || i || '-' || f,
			now() - interval '1 hour', now() - interval '1 hour', FALSE, '{}'::jsonb
		FROM generate_series(1, 40) AS i
		CROSS JOIN generate_series(1, 50) AS f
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
			('collector-aws-live', '123456789012', 'us-east-1', 's3',  '%s', '%s', 'succeeded', 'committed', now())
	`, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen))

	exec("aws_warning facts including tombstoned s3", fmt.Sprintf(`
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		) VALUES
			('warn-iam-denied', '%s', '%s', 'aws_warning', 'w-iam', 'aws', 'w-iam', now(), now(), FALSE,
			 '{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"iam"}'::jsonb),
			('warn-ec2-throttled', '%s', '%s', 'aws_warning', 'w-ec2', 'aws', 'w-ec2', now(), now(), FALSE,
			 '{"warning_kind":"loader_failed","error_class":"throttled","service_kind":"ec2"}'::jsonb),
			('warn-eks-notfound', '%s', '%s', 'aws_warning', 'w-eks', 'aws', 'w-eks', now(), now(), FALSE,
			 '{"warning_kind":"loader_failed","error_class":"not_found","service_kind":"eks"}'::jsonb),
			('warn-s3-tombstone', '%s', '%s', 'aws_warning', 'w-s3-tomb', 'aws', 'w-s3-tomb', now(), now(), TRUE,
			 '{"warning_kind":"permission_denied","error_class":"access_denied","service_kind":"s3"}'::jsonb)
	`, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen, targetScope, targetGen))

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
		bySvc[row.ServiceKind] = row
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
	if rec.WarningCount != 3 || !reflect.DeepEqual(rec.DeniedServices, []string{"iam"}) || !reflect.DeepEqual(rec.SkippedServices, []string{"ec2", "eks"}) {
		t.Fatalf("lifecycle warning rollup unexpected: %+v", rec)
	}

	scanPlan := explainStatementPlan(t, ctx, database, awsCloudScanStatusQuery, awsCloudScanStatusLimit+1)
	assertNoFactRecordsSeqScan(t, scanPlan, "awsCloudScanStatusQuery")

	lifecyclePlan := explainStatementPlan(
		t, ctx, database, listGenerationLifecycleQuery,
		targetScope, "", "", "", "", "", 51, false, []string{}, []string{},
	)
	assertNoFactRecordsSeqScan(t, lifecyclePlan, "listGenerationLifecycleQuery")
}
