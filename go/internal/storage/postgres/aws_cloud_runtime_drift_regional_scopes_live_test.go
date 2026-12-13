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

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type awsDriftLivePlanNode struct {
	NodeType         string                 `json:"Node Type"`
	RelationName     string                 `json:"Relation Name"`
	IndexName        string                 `json:"Index Name"`
	ActualRows       float64                `json:"Actual Rows"`
	SharedHitBlocks  int64                  `json:"Shared Hit Blocks"`
	SharedReadBlocks int64                  `json:"Shared Read Blocks"`
	Plans            []awsDriftLivePlanNode `json:"Plans"`
}

func (n awsDriftLivePlanNode) walk(visit func(awsDriftLivePlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

func openAWSDriftRegionalScopesLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN (or ESHU_REDUCER_FAIRNESS_PROOF_DSN) to run the #12045 AWS 3-part regional scope live proof")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "aws_drift_regional_scopes", applyAWSDriftRegionalScopesLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func applyAWSDriftRegionalScopesLiveSchema(ctx context.Context, database *sql.DB) error {
	want := []string{
		"001_ingestion_scopes.sql",
		"002_scope_generations.sql",
		"003_fact_records.sql",
		"090_fact_records_aws_cloud_runtime_drift_fencing_token_idx.sql",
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

func seedAWSDriftRegionalScopesCorpus(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	exec := func(label, stmt string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	exec("target scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id
		) VALUES
			('aws:123456789012:us-east-1',        'region', 'aws', 'aws:123456789012:us-east-1',        'aws', 'aws:123456789012:us-east-1',        now(), now(), 'active', 'gen-r3'),
			('aws:123456789012:us-east-1:ec2',    'region', 'aws', 'aws:123456789012:us-east-1:ec2',    'aws', 'aws:123456789012:us-east-1:ec2',    now(), now(), 'active', 'gen-ec2'),
			('aws:123456789012:us-east-1:lambda', 'region', 'aws', 'aws:123456789012:us-east-1:lambda', 'aws', 'aws:123456789012:us-east-1:lambda', now(), now(), 'active', 'gen-lambda'),
			('aws:123456789012:us-east-1:s3',     'region', 'aws', 'aws:123456789012:us-east-1:s3',     'aws', 'aws:123456789012:us-east-1:s3',     now(), now(), 'active', 'gen-s3'),
			('aws:123456789012:us-east-10',       'region', 'aws', 'aws:123456789012:us-east-10',       'aws', 'aws:123456789012:us-east-10',       now(), now(), 'active', 'gen-u10'),
			('aws:123456789012:us-east-10:ec2',   'region', 'aws', 'aws:123456789012:us-east-10:ec2',   'aws', 'aws:123456789012:us-east-10:ec2',   now(), now(), 'active', 'gen-u10-ec2'),
			('aws:123456789012:us-west-2',        'region', 'aws', 'aws:123456789012:us-west-2',        'aws', 'aws:123456789012:us-west-2',        now(), now(), 'active', 'gen-w2'),
			('aws:123456789012:us-west-2:rds',    'region', 'aws', 'aws:123456789012:us-west-2:rds',    'aws', 'aws:123456789012:us-west-2:rds',    now(), now(), 'active', 'gen-w2-rds'),
			('aws:123456789012:us-east-1:',       'region', 'aws', 'aws:123456789012:us-east-1:',       'aws', 'aws:123456789012:us-east-1:',       now(), now(), 'active', 'gen-malformed')
	`)

	exec("target generations", `
		INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
		) VALUES
			('gen-r3',        'aws:123456789012:us-east-1',        'scheduled', now(), now(), 'active', now()),
			('gen-r3-old',    'aws:123456789012:us-east-1',        'scheduled', now() - interval '1 day', now() - interval '1 day', 'superseded', now() - interval '1 day'),
			('gen-ec2',       'aws:123456789012:us-east-1:ec2',    'scheduled', now(), now(), 'active', now()),
			('gen-lambda',    'aws:123456789012:us-east-1:lambda', 'scheduled', now(), now(), 'active', now()),
			('gen-s3',        'aws:123456789012:us-east-1:s3',     'scheduled', now(), now(), 'active', now()),
			('gen-u10',       'aws:123456789012:us-east-10',       'scheduled', now(), now(), 'active', now()),
			('gen-u10-ec2',   'aws:123456789012:us-east-10:ec2',   'scheduled', now(), now(), 'active', now()),
			('gen-w2',        'aws:123456789012:us-west-2',        'scheduled', now(), now(), 'active', now()),
			('gen-w2-rds',    'aws:123456789012:us-west-2:rds',    'scheduled', now(), now(), 'active', now()),
			('gen-malformed', 'aws:123456789012:us-east-1:',       'scheduled', now(), now(), 'active', now())
	`)

	exec("background git scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id
		)
		SELECT 'git-repository-scope:repo-' || lpad(i::text, 4, '0'), 'repository', 'git',
		       'repo-' || i, 'git', 'repo-' || i, now(), now(), 'active', 'gen-git-' || i
		FROM generate_series(1, 800) AS i
	`)
	exec("background git generations", `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT 'gen-git-' || i, 'git-repository-scope:repo-' || lpad(i::text, 4, '0'), 'scheduled', now(), now(), 'active', now()
		FROM generate_series(1, 800) AS i
	`)
	exec("background aws scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id
		)
		SELECT 'aws:' || lpad((200000000000 + i)::text, 12, '0') || ':eu-west-1' || CASE WHEN i % 2 = 0 THEN ':ec2' ELSE '' END,
		       'region', 'aws', 'aws-bg-' || i, 'aws', 'aws-bg-' || i, now(), now(), 'active', 'gen-aws-bg-' || i
		FROM generate_series(1, 80) AS i
	`)
	exec("background aws generations", `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT 'gen-aws-bg-' || i,
		       'aws:' || lpad((200000000000 + i)::text, 12, '0') || ':eu-west-1' || CASE WHEN i % 2 = 0 THEN ':ec2' ELSE '' END,
		       'scheduled', now(), now(), 'active', now()
		FROM generate_series(1, 80) AS i
	`)

	// Target findings: 4 active + 1 tombstone + 2 superseded on 3-part us-east-1,
	// 3 on us-east-1:ec2, 2 on us-east-1:lambda, 0 on us-east-1:s3,
	// 2 each on us-east-10, us-east-10:ec2, us-west-2, us-west-2:rds.
	exec("target 3-part active findings", `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'drift-r3-' || i, 'aws:123456789012:us-east-1', 'gen-r3',
		       'reducer_aws_cloud_runtime_drift_finding', 'sk-r3-' || i, 'aws', 'sfk-r3-' || i,
		       timestamptz '2026-12-01T00:00:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-r3-'||i,'arn','arn:aws:ec2:us-east-1:123456789012:instance/i-r3-'||i,'finding_kind','unmanaged_runtime_resource','management_status','unmanaged')
		FROM generate_series(1, 4) AS i
	`)
	exec("target 3-part tombstoned and superseded findings", `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
			('drift-r3-tomb',  'aws:123456789012:us-east-1', 'gen-r3',     'reducer_aws_cloud_runtime_drift_finding', 'sk-r3-tomb',  'aws', 'sfk-r3-tomb',  timestamptz '2026-12-01T00:10:00Z', now(), true,  '{"canonical_id":"cid-tomb","finding_kind":"unmanaged_runtime_resource"}'::jsonb),
			('drift-r3-old-1', 'aws:123456789012:us-east-1', 'gen-r3-old', 'reducer_aws_cloud_runtime_drift_finding', 'sk-r3-old-1', 'aws', 'sfk-r3-old-1', timestamptz '2026-11-30T00:01:00Z', now(), false, '{"canonical_id":"cid-old-1","finding_kind":"unmanaged_runtime_resource"}'::jsonb),
			('drift-r3-old-2', 'aws:123456789012:us-east-1', 'gen-r3-old', 'reducer_aws_cloud_runtime_drift_finding', 'sk-r3-old-2', 'aws', 'sfk-r3-old-2', timestamptz '2026-11-30T00:02:00Z', now(), false, '{"canonical_id":"cid-old-2","finding_kind":"unmanaged_runtime_resource"}'::jsonb)
	`)
	exec("target 4-part and canary findings", `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'drift-ec2-' || i, 'aws:123456789012:us-east-1:ec2', 'gen-ec2', 'reducer_aws_cloud_runtime_drift_finding', 'sk-ec2-' || i, 'aws', 'sfk-ec2-' || i,
		       timestamptz '2026-12-01T01:00:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-ec2-'||i,'arn','arn:aws:ec2:us-east-1:123456789012:instance/i-ec2-'||i,'finding_kind','unmanaged_runtime_resource','management_status','unmanaged')
		FROM generate_series(1, 3) AS i
		UNION ALL
		SELECT 'drift-lam-' || i, 'aws:123456789012:us-east-1:lambda', 'gen-lambda', 'reducer_aws_cloud_runtime_drift_finding', 'sk-lam-' || i, 'aws', 'sfk-lam-' || i,
		       timestamptz '2026-12-01T02:00:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-lam-'||i,'arn','arn:aws:lambda:us-east-1:123456789012:function:fn-'||i,'finding_kind','unmanaged_runtime_resource','management_status','unmanaged')
		FROM generate_series(1, 2) AS i
		UNION ALL
		SELECT 'drift-u10-' || i, 'aws:123456789012:us-east-10', 'gen-u10', 'reducer_aws_cloud_runtime_drift_finding', 'sk-u10-' || i, 'aws', 'sfk-u10-' || i,
		       timestamptz '2026-12-01T03:00:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-u10-'||i,'finding_kind','unmanaged_runtime_resource')
		FROM generate_series(1, 2) AS i
		UNION ALL
		SELECT 'drift-u10ec2-' || i, 'aws:123456789012:us-east-10:ec2', 'gen-u10-ec2', 'reducer_aws_cloud_runtime_drift_finding', 'sk-u10ec2-' || i, 'aws', 'sfk-u10ec2-' || i,
		       timestamptz '2026-12-01T03:30:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-u10ec2-'||i,'finding_kind','unmanaged_runtime_resource')
		FROM generate_series(1, 2) AS i
		UNION ALL
		SELECT 'drift-w2-' || i, 'aws:123456789012:us-west-2', 'gen-w2', 'reducer_aws_cloud_runtime_drift_finding', 'sk-w2-' || i, 'aws', 'sfk-w2-' || i,
		       timestamptz '2026-12-01T04:00:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-w2-'||i,'finding_kind','unmanaged_runtime_resource')
		FROM generate_series(1, 2) AS i
		UNION ALL
		SELECT 'drift-w2rds-' || i, 'aws:123456789012:us-west-2:rds', 'gen-w2-rds', 'reducer_aws_cloud_runtime_drift_finding', 'sk-w2rds-' || i, 'aws', 'sfk-w2rds-' || i,
		       timestamptz '2026-12-01T04:30:00Z' + (i * interval '1 minute'), now(), false,
		       jsonb_build_object('canonical_id','cid-w2rds-'||i,'finding_kind','unmanaged_runtime_resource')
		FROM generate_series(1, 2) AS i
	`)
	exec("background git facts", `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'bg-git-' || s || '-' || f, 'git-repository-scope:repo-' || lpad(s::text, 4, '0'), 'gen-git-' || s,
		       'file', 'sk-git-' || s || '-' || f, 'git', 'sfk-git-' || s || '-' || f,
		       timestamptz '2026-11-01T00:00:00Z' + ((s * 15 + f) * interval '1 second'), now(), false,
		       jsonb_build_object('repo_id', 'repo-' || s, 'relative_path', 'src/file_' || f || '.go')
		FROM generate_series(1, 800) AS s, generate_series(1, 15) AS f
	`)
	exec("background aws drift facts", `
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'bg-aws-' || s || '-' || f,
		       'aws:' || lpad((200000000000 + s)::text, 12, '0') || ':eu-west-1' || CASE WHEN s % 2 = 0 THEN ':ec2' ELSE '' END,
		       'gen-aws-bg-' || s, 'reducer_aws_cloud_runtime_drift_finding', 'sk-bgaws-' || s || '-' || f, 'aws', 'sfk-bgaws-' || s || '-' || f,
		       timestamptz '2026-11-15T00:00:00Z' + ((s * 10 + f) * interval '1 second'), now(), false,
		       jsonb_build_object('canonical_id','cid-bg-'||s||'-'||f,'finding_kind','unmanaged_runtime_resource')
		FROM generate_series(1, 80) AS s, generate_series(1, 10) AS f
	`)

	exec("VACUUM ANALYZE ingestion_scopes", `VACUUM ANALYZE ingestion_scopes`)
	exec("VACUUM ANALYZE scope_generations", `VACUUM ANALYZE scope_generations`)
	exec("VACUUM ANALYZE fact_records", `VACUUM ANALYZE fact_records`)
}

func assertPreparedIndexPlan(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	paramTypes string,
	querySQL string,
	execArgsSQL string,
) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s(%s) AS %s", stmtName, paramTypes, querySQL)); err != nil {
		t.Fatalf("PREPARE %s: %v", stmtName, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+stmtName) }()

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("%s (%s) begin tx: %v", stmtName, mode, err)
		}
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s (%s) set plan_cache_mode: %v", stmtName, mode, err)
		}
		var raw []byte
		if err := tx.QueryRowContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s)", stmtName, execArgsSQL)).Scan(&raw); err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s (%s) EXPLAIN: %v", stmtName, mode, err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatalf("%s (%s) rollback: %v", stmtName, mode, err)
		}

		var docs []struct {
			Plan          awsDriftLivePlanNode `json:"Plan"`
			PlanningTime  float64              `json:"Planning Time"`
			ExecutionTime float64              `json:"Execution Time"`
		}
		if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
			t.Fatalf("%s (%s) decode explain JSON: %v (%d docs)\n%s", stmtName, mode, err, len(docs), raw)
		}

		var seqScans []string
		var indexes []string
		docs[0].Plan.walk(func(n awsDriftLivePlanNode) {
			if n.NodeType == "Seq Scan" {
				seqScans = append(seqScans, n.RelationName)
			}
			if n.IndexName != "" {
				indexes = append(indexes, n.NodeType+":"+n.IndexName)
			}
		})
		t.Logf("%s [%s]: planning_ms=%.3f execution_ms=%.3f actual_rows=%.0f shared_hit=%d shared_read=%d indexes=%v",
			stmtName, mode, docs[0].PlanningTime, docs[0].ExecutionTime, docs[0].Plan.ActualRows,
			docs[0].Plan.SharedHitBlocks, docs[0].Plan.SharedReadBlocks, indexes)
		if len(seqScans) > 0 {
			t.Fatalf("%s [%s] unexpectedly used Seq Scan on %v:\n%s", stmtName, mode, seqScans, raw)
		}
		if len(indexes) == 0 {
			t.Fatalf("%s [%s] did not report any index scan:\n%s", stmtName, mode, raw)
		}
	}
}

// TestAWSCloudRuntimeDriftRegionalScopesLive proves #12045 end-to-end against
// live PostgreSQL 18: 3-part regional AWS scopes and 4-part per-service slices
// are both admitted without region-prefix collisions, malformed trailing-colon
// scopes are excluded by the PG ARE regex, scoped tenant isolation binds across
// the parenthesized disjunction, and scoped finding reads plus both selector
// queries stay index-backed under both custom and generic plans.
func TestAWSCloudRuntimeDriftRegionalScopesLive(t *testing.T) {
	ctx, database := openAWSDriftRegionalScopesLiveDB(t)
	seedAWSDriftRegionalScopesCorpus(t, ctx, database)

	store := NewAWSCloudRuntimeDriftFindingStore(SQLDB{DB: database})

	// 1. Unscoped ListActiveFindings(account+region): matches 3-part + 4-part
	//    us-east-1 (9 rows) and excludes us-east-10, us-west-2, tombstones,
	//    and superseded generations.
	unscopedRows, err := store.ListActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID: "123456789012",
		Region:    "us-east-1",
		Limit:     100,
	})
	if err != nil {
		t.Fatalf("ListActiveFindings(unscoped): %v", err)
	}
	if len(unscopedRows) != 9 {
		t.Fatalf("ListActiveFindings(unscoped) returned %d rows, want 9", len(unscopedRows))
	}
	scopeCounts := map[string]int{}
	for _, r := range unscopedRows {
		scopeCounts[r.ScopeID]++
	}
	wantUnscopedCounts := map[string]int{
		"aws:123456789012:us-east-1":        4,
		"aws:123456789012:us-east-1:ec2":    3,
		"aws:123456789012:us-east-1:lambda": 2,
	}
	if !reflect.DeepEqual(scopeCounts, wantUnscopedCounts) {
		t.Fatalf("ListActiveFindings(unscoped) scope counts = %v, want %v", scopeCounts, wantUnscopedCounts)
	}

	// 2. Scoped ListActiveFindings(account+region) granted only the 3-part scope:
	//    returns ONLY the 4 exact 3-part rows with zero bleed from :ec2/:lambda.
	scoped3PartRows, err := store.ListActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1"},
		Limit:           100,
	})
	if err != nil {
		t.Fatalf("ListActiveFindings(scoped 3-part): %v", err)
	}
	if len(scoped3PartRows) != 4 {
		t.Fatalf("ListActiveFindings(scoped 3-part) returned %d rows, want 4", len(scoped3PartRows))
	}
	for _, r := range scoped3PartRows {
		if r.ScopeID != "aws:123456789012:us-east-1" {
			t.Fatalf("ListActiveFindings(scoped 3-part) leaked scope_id %q", r.ScopeID)
		}
	}

	// Cross-region grant must yield 0 rows (AND precedence over exact-or-prefix OR).
	crossRegionRows, err := store.ListActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-west-2"},
		Limit:           100,
	})
	if err != nil {
		t.Fatalf("ListActiveFindings(scoped cross-region): %v", err)
	}
	if len(crossRegionRows) != 0 {
		t.Fatalf("ListActiveFindings(scoped cross-region) returned %d rows, want 0", len(crossRegionRows))
	}

	// 3. CountActiveFindings (unscoped & scoped).
	if got, err := store.CountActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID: "123456789012",
		Region:    "us-east-1",
	}); err != nil || got != 9 {
		t.Fatalf("CountActiveFindings(unscoped) = (%d, %v), want (9, nil)", got, err)
	}
	if got, err := store.CountActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1"},
	}); err != nil || got != 4 {
		t.Fatalf("CountActiveFindings(scoped 3-part) = (%d, %v), want (4, nil)", got, err)
	}
	if got, err := store.CountActiveFindings(ctx, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-west-2"},
	}); err != nil || got != 0 {
		t.Fatalf("CountActiveFindings(scoped cross-region) = (%d, %v), want (0, nil)", got, err)
	}

	// 4. ListActiveReplatformingScopesPage (unscoped): includes 3-part (Service == "")
	//    and 4-part (including zero-finding s3), and EXCLUDES malformed trailing-colon
	//    canary aws:123456789012:us-east-1: via PG ARE regex.
	unscopedSelectors, err := store.ListActiveReplatformingScopesPage(ctx, 200, 0, nil)
	if err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage(unscoped): %v", err)
	}
	byScope := make(map[string]AWSReplatformingScopeSelectorRow, len(unscopedSelectors.Scopes))
	for _, s := range unscopedSelectors.Scopes {
		byScope[s.ScopeID] = s
	}
	if _, leaked := byScope["aws:123456789012:us-east-1:"]; leaked {
		t.Fatalf("ListActiveReplatformingScopesPage(unscoped) admitted malformed trailing-colon canary")
	}
	wantTargetSelectors := []AWSReplatformingScopeSelectorRow{
		{ScopeID: "aws:123456789012:us-east-1", AccountID: "123456789012", Region: "us-east-1", Service: "", FindingCount: 4},
		{ScopeID: "aws:123456789012:us-east-1:ec2", AccountID: "123456789012", Region: "us-east-1", Service: "ec2", FindingCount: 3},
		{ScopeID: "aws:123456789012:us-east-1:lambda", AccountID: "123456789012", Region: "us-east-1", Service: "lambda", FindingCount: 2},
		{ScopeID: "aws:123456789012:us-east-1:s3", AccountID: "123456789012", Region: "us-east-1", Service: "s3", FindingCount: 0},
		{ScopeID: "aws:123456789012:us-east-10", AccountID: "123456789012", Region: "us-east-10", Service: "", FindingCount: 2},
		{ScopeID: "aws:123456789012:us-east-10:ec2", AccountID: "123456789012", Region: "us-east-10", Service: "ec2", FindingCount: 2},
		{ScopeID: "aws:123456789012:us-west-2", AccountID: "123456789012", Region: "us-west-2", Service: "", FindingCount: 2},
		{ScopeID: "aws:123456789012:us-west-2:rds", AccountID: "123456789012", Region: "us-west-2", Service: "rds", FindingCount: 2},
	}
	for _, want := range wantTargetSelectors {
		got, ok := byScope[want.ScopeID]
		if !ok {
			t.Fatalf("ListActiveReplatformingScopesPage(unscoped) missing %q", want.ScopeID)
		}
		if got != want {
			t.Fatalf("ListActiveReplatformingScopesPage(unscoped) [%s] = %+v, want %+v", want.ScopeID, got, want)
		}
	}

	// Scoped ListActiveReplatformingScopesPage: returns exact granted valid scopes
	// and still rejects malformed trailing-colon canary even when explicitly allowed.
	scopedSelectors, err := store.ListActiveReplatformingScopesPage(ctx, 100, 0, []string{
		"aws:123456789012:us-east-1",
		"aws:123456789012:us-east-1:ec2",
		"aws:123456789012:us-east-1:s3",
		"aws:123456789012:us-east-1:",
	})
	if err != nil {
		t.Fatalf("ListActiveReplatformingScopesPage(scoped): %v", err)
	}
	wantScopedSelectors := []AWSReplatformingScopeSelectorRow{
		{ScopeID: "aws:123456789012:us-east-1", AccountID: "123456789012", Region: "us-east-1", Service: "", FindingCount: 4},
		{ScopeID: "aws:123456789012:us-east-1:ec2", AccountID: "123456789012", Region: "us-east-1", Service: "ec2", FindingCount: 3},
		{ScopeID: "aws:123456789012:us-east-1:s3", AccountID: "123456789012", Region: "us-east-1", Service: "s3", FindingCount: 0},
	}
	if !reflect.DeepEqual(scopedSelectors.Scopes, wantScopedSelectors) || scopedSelectors.Truncated {
		t.Fatalf("ListActiveReplatformingScopesPage(scoped) = (%+v, truncated=%v), want (%+v, false)",
			scopedSelectors.Scopes, scopedSelectors.Truncated, wantScopedSelectors)
	}

	// 5. EXPLAIN (ANALYZE, BUFFERS) under BOTH force_custom_plan and
	//    force_generic_plan verifying index-backed plans on scoped
	//    ListActiveFindings/CountActiveFindings and ListActiveReplatformingScopesPage.
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	scopedListSQL, _ := buildAWSCloudRuntimeDriftFindingQuery(false, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1"},
		Limit:           100,
	})
	assertPreparedIndexPlan(t, ctx, conn,
		"aws_drift_list_scoped_12045",
		"text, text, text, text[], int, int",
		scopedListSQL,
		"'reducer_aws_cloud_runtime_drift_finding', 'aws:123456789012:us-east-1', 'aws:123456789012:us-east-1:%', ARRAY['aws:123456789012:us-east-1']::text[], 100, 0",
	)

	scopedCountSQL, _ := buildAWSCloudRuntimeDriftFindingQuery(true, AWSCloudRuntimeDriftFindingFilter{
		AccountID:       "123456789012",
		Region:          "us-east-1",
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:123456789012:us-east-1"},
	})
	assertPreparedIndexPlan(t, ctx, conn,
		"aws_drift_count_scoped_12045",
		"text, text, text, text[]",
		scopedCountSQL,
		"'reducer_aws_cloud_runtime_drift_finding', 'aws:123456789012:us-east-1', 'aws:123456789012:us-east-1:%', ARRAY['aws:123456789012:us-east-1']::text[]",
	)

	assertPreparedIndexPlan(t, ctx, conn,
		"aws_drift_selectors_unscoped_12045",
		"text, int",
		listActiveReplatformingScopesSQL,
		"'reducer_aws_cloud_runtime_drift_finding', 101",
	)

	assertPreparedIndexPlan(t, ctx, conn,
		"aws_drift_selectors_scoped_12045",
		"text, text[], int",
		listScopedActiveReplatformingScopesSQL,
		"'reducer_aws_cloud_runtime_drift_finding', ARRAY['aws:123456789012:us-east-1','aws:123456789012:us-east-1:ec2','aws:123456789012:us-east-1:s3','aws:123456789012:us-east-1:']::text[], 101",
	)
}
