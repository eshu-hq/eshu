// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/security"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type findingsCovTxQueryer struct{ tx *sql.Tx }

func (q findingsCovTxQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.tx.QueryContext(ctx, query, args...)
}

type findingsCovExplainNode struct {
	NodeType            string                   `json:"Node Type"`
	RelationName        string                   `json:"Relation Name"`
	IndexName           string                   `json:"Index Name"`
	IndexCond           string                   `json:"Index Cond"`
	ActualRows          float64                  `json:"Actual Rows"`
	ActualLoops         float64                  `json:"Actual Loops"`
	RowsRemovedByFilter float64                  `json:"Rows Removed by Filter"`
	SharedHitBlocks     int64                    `json:"Shared Hit Blocks"`
	SharedReadBlocks    int64                    `json:"Shared Read Blocks"`
	Plans               []findingsCovExplainNode `json:"Plans"`
}

func (n findingsCovExplainNode) walk(visit func(findingsCovExplainNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

type findingsCovExplainResult struct {
	Plan          findingsCovExplainNode
	PlanningTime  float64
	ExecutionTime float64
	RawJSON       string
}

func openFindingsCoverageLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	for _, envVar := range []string{"ESHU_POSTGRES_DSN", "ESHU_TEST_POSTGRES_DSN"} {
		if dsn := strings.TrimSpace(os.Getenv(envVar)); dsn != "" {
			database := postgresproof.OpenIsolatedSchema(t, dsn, "sec_findings_cov", applyFindingsCoverageLiveSchema)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			t.Cleanup(cancel)
			return ctx, database
		}
	}
	ctx, db := postgresproof.OpenDisposableDatabase(
		t,
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"),
		os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"),
		2*time.Minute,
	)
	if err := applyFindingsCoverageLiveSchema(ctx, db); err != nil {
		t.Fatalf("applyFindingsCoverageLiveSchema(): %v", err)
	}
	return ctx, db
}

func applyFindingsCoverageLiveSchema(ctx context.Context, database *sql.DB) error {
	want := []string{
		"001_ingestion_scopes.sql",
		"002_scope_generations.sql",
		"003_fact_records.sql",
		"099_fact_records_keyset_index.sql",
		"445_ingestion_scopes_aws_account_region_idx.sql",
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
		sqlText := strings.ReplaceAll(def.SQL, "CREATE INDEX CONCURRENTLY", "CREATE INDEX")
		if _, err := database.ExecContext(ctx, sqlText); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

func explainFindingsCovPlan(t *testing.T, ctx context.Context, conn *sql.Conn, stmtName, planMode, query, execArgsSQL string) findingsCovExplainResult {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("PREPARE %s (%s): %v", stmtName, planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("SET plan_cache_mode=%s: %v", planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()

	var raw string
	if err := conn.QueryRowContext(
		ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE "+stmtName+"("+execArgsSQL+")",
	).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s (%s): %v", stmtName, planMode, err)
	}
	var payload []struct {
		Plan          findingsCovExplainNode `json:"Plan"`
		PlanningTime  float64                `json:"Planning Time"`
		ExecutionTime float64                `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("decode EXPLAIN JSON: err=%v raw=%s", err, raw)
	}
	t.Logf("%s [%s] planning=%.3fms execution=%.3fms", stmtName, planMode, payload[0].PlanningTime, payload[0].ExecutionTime)
	return findingsCovExplainResult{
		Plan:          payload[0].Plan,
		PlanningTime:  payload[0].PlanningTime,
		ExecutionTime: payload[0].ExecutionTime,
		RawJSON:       raw,
	}
}

func assertFindingsCovExplainIndexed(t *testing.T, res findingsCovExplainResult, label string, wantScopeIdx []string) {
	t.Helper()
	sawScopeIdx := false
	sawFactIdx := false
	res.Plan.walk(func(n findingsCovExplainNode) {
		switch n.RelationName {
		case "ingestion_scopes":
			if n.NodeType == "Seq Scan" {
				t.Errorf("%s used Seq Scan on ingestion_scopes:\n%s", label, res.RawJSON)
			}
			for _, allowed := range wantScopeIdx {
				if n.IndexName == allowed {
					sawScopeIdx = true
				}
			}
			if n.NodeType == "Bitmap Heap Scan" {
				n.walk(func(child findingsCovExplainNode) {
					if child.NodeType != "Bitmap Index Scan" {
						return
					}
					for _, allowed := range wantScopeIdx {
						if child.IndexName == allowed {
							sawScopeIdx = true
						}
					}
				})
			}
		case "fact_records":
			if n.NodeType == "Seq Scan" {
				t.Errorf("%s used Seq Scan on fact_records:\n%s", label, res.RawJSON)
			}
			if n.IndexName == "fact_records_scope_generation_idx" || n.IndexName == "fact_records_collector_status_active_idx" {
				sawFactIdx = true
			} else {
				t.Errorf("%s used unexpected fact_records index %q:\n%s", label, n.IndexName, res.RawJSON)
			}
			if !strings.Contains(n.IndexCond, "fact_kind") {
				t.Errorf("%s fact_records Index Cond missing fact_kind: %q", label, n.IndexCond)
			}
		}
	})
	if !sawScopeIdx {
		t.Errorf("%s did not use expected ingestion_scopes index %v:\n%s", label, wantScopeIdx, res.RawJSON)
	}
	if !sawFactIdx {
		t.Errorf("%s did not use expected fact_records warning seek index:\n%s", label, res.RawJSON)
	}
	if res.ExecutionTime >= 50.0 {
		t.Errorf("%s Execution Time = %.3f ms, want < 50.0 ms", label, res.ExecutionTime)
	}
}

// TestSecurityFindingsCoverageWarningsExplainLive proves
// PostgresFindingsCoverageStore (ActiveWarningsAllSQL,
// ActiveWarningsByAccountSQL, ActiveWarningsScopedSQL) on a QA-sized live
// PostgreSQL 18 corpus (40 active AWS scopes + 200 git scopes, 15,000+ facts,
// unread/capped/not-subscribed/complete/tombstoned/superseded fixtures) under
// auto and force_generic_plan, measuring per-request p50/p95/max latency (AC4).
func TestSecurityFindingsCoverageWarningsExplainLive(t *testing.T) {
	ctx, database := openFindingsCoverageLiveDB(t)
	exec := func(label, q string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}

	exec("git scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT 'git:repo-' || i, 'repository', 'git', 'repo-' || i, 'git', 'p0',
			now(), now(), 'active', 'gen-git-' || i, '{}'::jsonb
		FROM generate_series(1, 200) AS i
	`)
	exec("git generations", `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'gen-git-' || i, 'git:repo-' || i, 'scheduled', now(), now(), 'active', '{}'::jsonb
		FROM generate_series(1, 200) AS i
	`)
	exec("aws scopes", `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT
			'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws', 'account', 'aws',
			'10000000' || lpad(i::text, 4, '0'), 'aws', 'p' || (i % 4),
			now(), now(), 'active', 'gen-aws-' || i, '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec("aws active generations", `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'gen-aws-' || i, 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'scheduled', now(), now(), 'active', '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec("aws superseded generation on scope 40", `
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		VALUES ('gen-aws-40-old', 'aws:100000000040:us-east-1:aws', 'scheduled', now() - interval '1 day', now() - interval '1 day', 'superseded', '{}'::jsonb)
	`)
	exec("10,000 background non-warning facts", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'fact-bg-' || i || '-' || f,
			'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_resource', 'sfk-' || i || '-' || f,
			'aws', 'src-' || i || '-' || f, now(), now(), FALSE, '{}'::jsonb, fact_domain_family('aws_resource')
		FROM generate_series(1, 40) AS i
		CROSS JOIN generate_series(1, 250) AS f
	`)
	exec("5,000 hot scope non-warning facts", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'fact-hot-' || f, 'aws:100000000001:us-east-1:aws', 'gen-aws-1',
			'cloud_security_finding', 'sfk-hot-' || f, 'aws', 'src-hot-' || f, now(), now(), FALSE, '{}'::jsonb, fact_domain_family('cloud_security_finding')
		FROM generate_series(1, 5000) AS f
	`)
	exec("qa warnings (unread, tombstoned, superseded)", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		VALUES (
			'warn-unread-1', 'aws:100000000001:us-east-1:aws', 'gen-aws-1', 'aws_warning', 'w-u-1',
			'aws', 'w-u-1', now(), now(), FALSE,
			'{"account_id":"100000000001","region":"us-east-1","service_kind":"securityhub","warning_kind":"loader_failed","error_class":"network_timeout","attributes":{"effect":"loader-failed","error_code":"ClaimBudgetExhausted","operation":"Load"}}'::jsonb, fact_domain_family('aws_warning')
		),
		(
			'warn-tomb-17', 'aws:100000000017:us-east-1:aws', 'gen-aws-17', 'aws_warning', 'w-t-17',
			'aws', 'w-t-17', now(), now(), TRUE,
			'{"account_id":"100000000017","region":"us-east-1","service_kind":"guardduty","warning_kind":"loader_failed","error_class":"network_timeout","attributes":{"effect":"loader-failed","error_code":"ClaimBudgetExhausted","operation":"Load"}}'::jsonb, fact_domain_family('aws_warning')
		),
		(
			'warn-old-40', 'aws:100000000040:us-east-1:aws', 'gen-aws-40-old', 'aws_warning', 'w-old-40',
			'aws', 'w-old-40', now() - interval '1 day', now() - interval '1 day', FALSE,
			'{"account_id":"100000000040","region":"us-east-1","service_kind":"guardduty","warning_kind":"loader_failed","error_class":"network_timeout","attributes":{"effect":"loader-failed","error_code":"ClaimBudgetExhausted","operation":"Load"}}'::jsonb, fact_domain_family('aws_warning')
		)
	`)
	exec("7 inspector2 cap warnings", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'warn-insp-cap-' || i, 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_warning', 'w-ic-' || i, 'aws', 'w-ic-' || i, now(), now(), FALSE,
			jsonb_build_object(
				'account_id', '10000000' || lpad(i::text, 4, '0'),
				'region', 'us-east-1', 'service_kind', 'inspector2',
				'warning_kind', 'loader_failed', 'error_class', 'loader_error',
				'attributes', jsonb_build_object('effect', 'inspector2-findings-cap-truncated', 'operation', 'ListFindings', 'finding_limit', 500)
			), fact_domain_family('aws_warning')
		FROM generate_series(2, 8) AS i
	`)
	exec("9 securityhub cap warnings", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'warn-sh-cap-' || i, 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_warning', 'w-sc-' || i, 'aws', 'w-sc-' || i, now(), now(), FALSE,
			jsonb_build_object(
				'account_id', '10000000' || lpad(i::text, 4, '0'),
				'region', 'us-east-1', 'service_kind', 'securityhub',
				'warning_kind', 'loader_failed', 'error_class', 'loader_error',
				'attributes', jsonb_build_object('effect', 'securityhub-findings-cap-truncated', 'operation', 'GetFindings', 'finding_limit', 500)
			), fact_domain_family('aws_warning')
		FROM generate_series(2, 10) AS i
	`)
	exec("6 securityhub not-subscribed warnings", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		SELECT
			'warn-sh-ns-' || i, 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_warning', 'w-sn-' || i, 'aws', 'w-sn-' || i, now(), now(), FALSE,
			jsonb_build_object(
				'account_id', '10000000' || lpad(i::text, 4, '0'),
				'region', 'us-east-1', 'service_kind', 'securityhub',
				'warning_kind', 'service_skipped', 'error_class', 'not_found',
				'attributes', jsonb_build_object('effect', 'securityhub-not-subscribed', 'operation', 'DescribeHub')
			), fact_domain_family('aws_warning')
		FROM generate_series(11, 16) AS i
	`)
	exec("aws_service_attempt matrix fixtures (covered, degraded, failed, tombstoned, superseded)", `
		INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
		)
		VALUES
		('att-gd-ok-1', 'aws:100000000001:us-east-1:aws', 'gen-aws-1', 'aws_service_attempt', 'a-gd-1', 'aws', 'a-gd-1', now(), now(), FALSE, '{"account_id":"100000000001","region":"us-east-1","service_kind":"guardduty","outcome":"succeeded"}'::jsonb, fact_domain_family('aws_service_attempt')),
		('att-cfg-ok-1', 'aws:100000000001:us-east-1:aws', 'gen-aws-1', 'aws_service_attempt', 'a-cfg-1', 'aws', 'a-cfg-1', now(), now(), FALSE, '{"account_id":"100000000001","region":"us-east-1","service_kind":"config","outcome":"succeeded"}'::jsonb, fact_domain_family('aws_service_attempt')),
		('att-sh-deg-2', 'aws:100000000002:us-east-1:aws', 'gen-aws-2', 'aws_service_attempt', 'a-sh-2', 'aws', 'a-sh-2', now(), now(), FALSE, '{"account_id":"100000000002","region":"us-east-1","service_kind":"securityhub","outcome":"degraded"}'::jsonb, fact_domain_family('aws_service_attempt')),
		('att-gd-fail-18', 'aws:100000000018:us-east-1:aws', 'gen-aws-18', 'aws_service_attempt', 'a-gd-18', 'aws', 'a-gd-18', now(), now(), FALSE, '{"account_id":"100000000018","region":"us-east-1","service_kind":"guardduty","outcome":"failed"}'::jsonb, fact_domain_family('aws_service_attempt')),
		('att-gd-tomb-17', 'aws:100000000017:us-east-1:aws', 'gen-aws-17', 'aws_service_attempt', 'a-gd-17', 'aws', 'a-gd-17', now(), now(), TRUE, '{"account_id":"100000000017","region":"us-east-1","service_kind":"guardduty","outcome":"succeeded"}'::jsonb, fact_domain_family('aws_service_attempt')),
		('att-gd-old-40', 'aws:100000000040:us-east-1:aws', 'gen-aws-40-old', 'aws_service_attempt', 'a-gd-40', 'aws', 'a-gd-40', now() - interval '1 day', now() - interval '1 day', FALSE, '{"account_id":"100000000040","region":"us-east-1","service_kind":"guardduty","outcome":"succeeded"}'::jsonb, fact_domain_family('aws_service_attempt'))
	`)
	exec("VACUUM ANALYZE", `VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`)

	store := security.NewPostgresFindingsCoverageStoreWithReadStore(storagepostgres.SQLDB{DB: database})
	gotAll, err := store.SummarizeFindingsCoverage(ctx, security.FindingsCoverageFilter{})
	if err != nil {
		t.Fatalf("SummarizeFindingsCoverage(all): %v", err)
	}
	wantAll := security.FindingsCoverageSummary{
		UnreadByService:        map[string]int{"securityhub": 1},
		CappedByService:        map[string]int{"inspector2": 7, "securityhub": 9},
		NotSubscribedByService: map[string]int{"securityhub": 6},
	}
	if !reflect.DeepEqual(gotAll, wantAll) {
		t.Fatalf("SummarizeFindingsCoverage(all) = %+v, want %+v", gotAll, wantAll)
	}

	gotGD, err := store.SummarizeFindingsCoverage(ctx, security.FindingsCoverageFilter{SourceService: "guardduty"})
	if err != nil {
		t.Fatalf("SummarizeFindingsCoverage(guardduty): %v", err)
	}
	if !reflect.DeepEqual(gotGD, security.FindingsCoverageSummary{}) {
		t.Fatalf("SummarizeFindingsCoverage(guardduty) = %+v, want empty", gotGD)
	}

	gotScoped, err := store.SummarizeFindingsCoverage(ctx, security.FindingsCoverageFilter{
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:100000000001:us-east-1:aws"},
	})
	if err != nil {
		t.Fatalf("SummarizeFindingsCoverage(scoped): %v", err)
	}
	if !reflect.DeepEqual(gotScoped, security.FindingsCoverageSummary{UnreadByService: map[string]int{"securityhub": 1}}) {
		t.Fatalf("SummarizeFindingsCoverage(scoped) = %+v, want securityhub unread=1 only", gotScoped)
	}

	durs := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		t0 := time.Now()
		if _, err := store.SummarizeFindingsCoverage(ctx, security.FindingsCoverageFilter{}); err != nil {
			t.Fatalf("timed SummarizeFindingsCoverage(%d): %v", i, err)
		}
		durs = append(durs, time.Since(t0))
	}
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	t.Logf("QA-sized SummarizeFindingsCoverage(all, 40 AWS scopes / 15k+ facts, n=25): p50=%s p95=%s max=%s",
		durs[len(durs)/2], durs[(len(durs)*95)/100], durs[len(durs)-1])

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("database.Conn(): %v", err)
	}
	defer func() { _ = conn.Close() }()

	for _, mode := range []string{"auto", "force_generic_plan"} {
		allRes := explainFindingsCovPlan(t, ctx, conn, "cov_all_"+mode, mode, pgseccov.ActiveWarningsAllSQL,
			fmt.Sprintf(`'', %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, allRes, "ActiveWarningsAllSQL ["+mode+"]", []string{"ingestion_scopes_source_idx"})

		acctRes := explainFindingsCovPlan(t, ctx, conn, "cov_acct_"+mode, mode, pgseccov.ActiveWarningsByAccountSQL,
			fmt.Sprintf(`'100000000001', '', %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, acctRes, "ActiveWarningsByAccountSQL ["+mode+"]", []string{"ingestion_scopes_aws_account_region_idx", "ingestion_scopes_source_idx"})

		scopedRes := explainFindingsCovPlan(t, ctx, conn, "cov_scoped_"+mode, mode, pgseccov.ActiveWarningsScopedSQL,
			fmt.Sprintf(`ARRAY['aws:100000000001:us-east-1:aws'], '', '', %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, scopedRes, "ActiveWarningsScopedSQL ["+mode+"]", []string{"ingestion_scopes_pkey", "ingestion_scopes_source_idx"})

		matAll := explainFindingsCovPlan(t, ctx, conn, "cov_mat_all_"+mode, mode, pgseccov.ActiveMatrixAllSQL,
			fmt.Sprintf(`'', %d, %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxAttemptsPerScope+1, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, matAll, "ActiveMatrixAllSQL ["+mode+"]", []string{"ingestion_scopes_source_idx"})

		matAcct := explainFindingsCovPlan(t, ctx, conn, "cov_mat_acct_"+mode, mode, pgseccov.ActiveMatrixByAccountSQL,
			fmt.Sprintf(`'100000000001', '', %d, %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxAttemptsPerScope+1, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, matAcct, "ActiveMatrixByAccountSQL ["+mode+"]", []string{"ingestion_scopes_aws_account_region_idx", "ingestion_scopes_source_idx"})

		matScoped := explainFindingsCovPlan(t, ctx, conn, "cov_mat_scoped_"+mode, mode, pgseccov.ActiveMatrixScopedSQL,
			fmt.Sprintf(`ARRAY['aws:100000000001:us-east-1:aws'], '', '', %d, %d, %d, %d`, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxAttemptsPerScope+1, pgseccov.MaxWarningsPerScope+1))
		assertFindingsCovExplainIndexed(t, matScoped, "ActiveMatrixScopedSQL ["+mode+"]", []string{"ingestion_scopes_pkey", "ingestion_scopes_source_idx"})
	}

	verifyCoverageMatrixLiveAndRestrictedRole(t, ctx, database)
}

func verifyCoverageMatrixLiveAndRestrictedRole(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	var schemaName string
	if err := database.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schemaName); err != nil {
		t.Fatalf("current_schema: %v", err)
	}
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	role := "eshu_sec_cov_ro_" + hex.EncodeToString(suffix[:])
	if _, err := database.ExecContext(ctx, `CREATE ROLE `+role+` NOLOGIN`); err != nil {
		t.Fatalf("create restricted role (%s): %v", role, err)
	}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, stmt := range []string{
			fmt.Sprintf(`REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA %q FROM %s`, schemaName, role),
			fmt.Sprintf(`REVOKE ALL PRIVILEGES ON SCHEMA %q FROM %s`, schemaName, role),
			`DROP OWNED BY ` + role,
			`DROP ROLE IF EXISTS ` + role,
		} {
			if _, err := database.ExecContext(cleanCtx, stmt); err != nil {
				t.Errorf("cleanup restricted role (%s): %v", stmt, err)
			}
		}
	})
	for _, stmt := range []string{
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %q TO %s`, schemaName, role),
		fmt.Sprintf(`GRANT SELECT (active_generation_id, scope_id, source_system, status) ON %q.ingestion_scopes TO %s`, schemaName, role),
		fmt.Sprintf(`GRANT SELECT (fact_id, fact_kind, generation_id, is_tombstone, observed_at, payload, scope_id) ON %q.fact_records TO %s`, schemaName, role),
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("setup restricted role (%s): %v", stmt, err)
		}
	}

	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+role); err != nil {
		t.Fatalf("SET LOCAL ROLE: %v", err)
	}

	roStore := security.NewPostgresFindingsCoverageStoreWithReadStore(findingsCovTxQueryer{tx: tx})
	allMat, err := roStore.ReadCoverageMatrix(ctx, security.FindingsCoverageMatrixFilter{})
	if err != nil {
		t.Fatalf("restricted-role ReadCoverageMatrix(all): %v", err)
	}
	wantStates := map[string]int{"covered": 2, "capped": 16, "not_subscribed": 6, "unread": 1, "failed": 1}
	if !reflect.DeepEqual(allMat.Summary.CountsByState, wantStates) {
		t.Fatalf("restricted-role CountsByState = %+v, want %+v", allMat.Summary.CountsByState, wantStates)
	}
	if acctMat, err := roStore.ReadCoverageMatrix(ctx, security.FindingsCoverageMatrixFilter{AccountID: "100000000001"}); err != nil || len(acctMat.Rows) != 3 {
		t.Fatalf("restricted-role ReadCoverageMatrix(by-account) = (%d rows, %v), want 3 rows", len(acctMat.Rows), err)
	}
	scopedMat, err := roStore.ReadCoverageMatrix(ctx, security.FindingsCoverageMatrixFilter{
		Scoped: true, AllowedScopeIDs: []string{"aws:100000000001:us-east-1:aws"},
	})
	if err != nil || len(scopedMat.Rows) != 3 || scopedMat.Summary.CountsByState["covered"] != 2 || scopedMat.Summary.CountsByState["unread"] != 1 {
		t.Fatalf("restricted-role ReadCoverageMatrix(scoped) = (%+v, %v)", scopedMat, err)
	}
}
