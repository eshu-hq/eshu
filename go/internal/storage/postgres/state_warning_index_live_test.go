// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	statestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/state"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	terraformStateWarningIndexName = "fact_records_terraform_state_warning_idx"
)

type capturingSQLDBQueryer struct {
	db      *sql.DB
	queries []string
}

func (q *capturingSQLDBQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return q.db.QueryContext(ctx, query, args...)
}

type recentWarningsPlanNode struct {
	NodeType         string                   `json:"Node Type"`
	RelationName     string                   `json:"Relation Name"`
	IndexName        string                   `json:"Index Name"`
	ActualLoops      float64                  `json:"Actual Loops"`
	ActualRows       float64                  `json:"Actual Rows"`
	SharedHitBlocks  int64                    `json:"Shared Hit Blocks"`
	SharedReadBlocks int64                    `json:"Shared Read Blocks"`
	Plans            []recentWarningsPlanNode `json:"Plans"`
}

func (n recentWarningsPlanNode) walk(visit func(recentWarningsPlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

func openRecentWarningsLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "tfstate_recent_warnings_idx", applyRecentWarningsLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func applyRecentWarningsLiveSchema(ctx context.Context, database *sql.DB) error {
	// Wave 2A: the pre-squash per-file migrations this helper used to
	// slice are folded into 001_baseline.sql; apply the full baseline
	// bootstrap so the proof runs against the shipped catalog.
	return ApplyBootstrap(ctx, SQLDB{DB: database})
}

func assertTerraformStateWarningIndexValid(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	var isValid, isReady bool
	err := database.QueryRowContext(ctx, `
		SELECT idx.indisvalid, idx.indisready
		FROM pg_index AS idx
		JOIN pg_class AS rel ON rel.oid = idx.indexrelid
		JOIN pg_namespace AS ns ON ns.oid = rel.relnamespace
		WHERE ns.nspname = current_schema()
		  AND rel.relname = $1
	`, terraformStateWarningIndexName).Scan(&isValid, &isReady)
	if err != nil {
		t.Fatalf("lookup index %s in current_schema(): %v", terraformStateWarningIndexName, err)
	}
	if !isValid || !isReady {
		t.Fatalf("index %s indisvalid=%t indisready=%t, want true/true", terraformStateWarningIndexName, isValid, isReady)
	}
}

func derivePreChangeRecentWarningsOracle(shipped string) (string, error) {
	_, rest, ok := strings.Cut(shipped, "), raw_warning_rows AS (")
	if !ok {
		return "", fmt.Errorf("missing warning_facts/raw_warning_rows boundary")
	}
	oracle := "\nWITH raw_warning_rows AS (" + rest
	const (
		matFrom   = "FROM warning_facts AS fact"
		origFrom  = "FROM fact_records AS fact"
		matWhere  = "WHERE scope.scope_kind IN ('state_snapshot', 'repository')"
		origWhere = "WHERE fact.fact_kind = 'terraform_state_warning'\n      AND scope.scope_kind IN ('state_snapshot', 'repository')"
	)
	if !strings.Contains(oracle, matFrom) || !strings.Contains(oracle, matWhere) {
		return "", fmt.Errorf("missing expected FROM/WHERE anchor in shipped query")
	}
	oracle = strings.Replace(oracle, matFrom, origFrom, 1)
	oracle = strings.Replace(oracle, matWhere, origWhere, 1)
	return oracle, nil
}

func seedRecentWarningsSkewFixture(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT
			'scope:git:repo-' || i, 'repository', 'git', 'org/repo-' || i, 'git',
			'p' || (i % 16), now() - interval '1 hour', now() - interval '1 hour',
			'active', 'gen:git:repo-' || i || ':g5', jsonb_build_object('repo_id', 'repository:r_' || i)
		FROM generate_series(1, 850) AS i`,
		`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT
			'state_snapshot:s3:loc-' || i, 'state_snapshot', 'terraform_state',
			's3://bucket/loc-' || i || '/terraform.tfstate', 'terraform_state',
			'tf' || i, now() - interval '30 minutes', now() - interval '30 minutes',
			'active', 'terraform_state:state_snapshot:s3:loc-' || i || ':lin-' || i || ':serial:5',
			jsonb_build_object('locator_hash', 'loc-' || i, 'backend_kind', 's3')
		FROM generate_series(1, 8) AS i`,
		`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload
		)
		SELECT
			'scope:other:' || k || ':' || i,
			CASE k
				WHEN 1 THEN 'oci_repository'
				WHEN 2 THEN 'aws_account_region'
				WHEN 3 THEN 'kubernetes_cluster'
				WHEN 4 THEN 'github_org'
				WHEN 5 THEN 'vulnerability_feed'
				WHEN 6 THEN 'package_registry'
				ELSE 'cloud_account'
			END,
			'other_' || k, 'other/' || k || '/' || i,
			CASE k
				WHEN 1 THEN 'oci_registry'
				WHEN 2 THEN 'aws'
				WHEN 3 THEN 'kubernetes'
				WHEN 4 THEN 'github'
				WHEN 5 THEN 'osv'
				WHEN 6 THEN 'npm'
				ELSE 'gcp'
			END,
			'other-' || k, now() - interval '1 hour', now() - interval '1 hour',
			'active', NULL, '{}'::jsonb
		FROM generate_series(1, 7) AS k
		CROSS JOIN generate_series(1, 1000) AS i`,
		`INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
		)
		SELECT
			'gen:git:repo-' || i || ':g' || g, 'scope:git:repo-' || i, 'sync',
			now() - ((6 - g) || ' hours')::interval, now() - ((6 - g) || ' hours')::interval,
			CASE WHEN g = 5 THEN 'active' ELSE 'superseded' END, '{}'::jsonb
		FROM generate_series(1, 850) AS i
		CROSS JOIN generate_series(1, 5) AS g`,
		`INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
		)
		SELECT
			'terraform_state:state_snapshot:s3:loc-' || i || ':lin-' || i || ':serial:' || g,
			'state_snapshot:s3:loc-' || i, 'snapshot',
			now() - ((6 - g) || ' hours')::interval, now() - ((6 - g) || ' hours')::interval,
			CASE WHEN g = 5 THEN 'active' ELSE 'superseded' END, '{}'::jsonb
		FROM generate_series(1, 8) AS i
		CROSS JOIN generate_series(1, 5) AS g`,
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact:bg:repo-' || i || ':g' || g || ':f' || f,
			'scope:git:repo-' || i, 'gen:git:repo-' || i || ':g' || g,
			CASE WHEN f % 2 = 0 THEN 'file' ELSE 'content_entity' END,
			fact_domain_family(CASE WHEN f % 2 = 0 THEN 'file' ELSE 'content_entity' END),
			'sfk:' || i || ':' || f, 'git', 'src:' || i || ':' || f,
			now() - ((6 - g) || ' hours')::interval - (f || ' seconds')::interval,
			now() - ((6 - g) || ' hours')::interval, FALSE,
			jsonb_build_object('repo_id', 'repository:r_' || i, 'relative_path', 'src/file_' || f || '.go')
		FROM generate_series(1, 850) AS i
		CROSS JOIN generate_series(1, 5) AS g
		CROSS JOIN generate_series(1, 20) AS f`,
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact:warn:loc-1:w' || w,
			'state_snapshot:s3:loc-1',
			'terraform_state:state_snapshot:s3:loc-1:lin-1:serial:' || ((w % 5) + 1),
			'terraform_state_warning', fact_domain_family('terraform_state_warning'), 'warn:loc-1:' || w, 'terraform_state', 'warn:loc-1:' || w,
			now() - (w || ' minutes')::interval, now() - (w || ' minutes')::interval, FALSE,
			jsonb_build_object(
				'warning_kind', 'output_value_dropped',
				'reason', 'sensitive_composite_output',
				'severity', 'info',
				'actionability', 'accepted_guardrail',
				'source', 'outputs.secret_' || w,
				'source_handle', 'state_snapshot:s3:loc-1'
			)
		FROM generate_series(1, 65) AS w`,
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact:warn:loc-' || i || ':w' || w,
			'state_snapshot:s3:loc-' || i,
			'terraform_state:state_snapshot:s3:loc-' || i || ':lin-' || i || ':serial:' || CASE WHEN w = 1 THEN 5 ELSE 2 END,
			'terraform_state_warning', fact_domain_family('terraform_state_warning'), 'warn:loc-' || i || ':' || w, 'terraform_state', 'warn:loc-' || i || ':' || w,
			now() - (w || ' minutes')::interval, now() - (w || ' minutes')::interval, FALSE,
			jsonb_build_object(
				'warning_kind', 'state_in_vcs',
				'reason', 'approved_local',
				'severity', 'info',
				'actionability', 'accepted_guardrail',
				'source', 'git_local_file',
				'source_handle', 'state_snapshot:s3:loc-' || i
			)
		FROM generate_series(2, 8) AS i
		CROSS JOIN generate_series(1, 3) AS w`,
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact:warn:git:' || i || ':g' || g,
			'scope:git:repo-' || i, 'gen:git:repo-' || i || ':g' || g,
			'terraform_state_warning', fact_domain_family('terraform_state_warning'), 'warn:git:' || i || ':' || g, 'git', 'warn:git:' || i || ':' || g,
			now() - ((6 - g) || ' minutes')::interval, now() - ((6 - g) || ' minutes')::interval, FALSE,
			jsonb_build_object(
				'warning_kind', 'unresolved_backend_expression',
				'reason', 'missing_variable_default',
				'severity', 'blocking',
				'actionability', 'blocking_evidence',
				'source', 'terraform_backend',
				'repo_id', 'repository:r_' || i,
				'source_path', 'env/backend.tf'
			)
		FROM generate_series(1, 5) AS i
		CROSS JOIN (VALUES (3), (5)) AS gens(g)`,
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		VALUES (
			'fact:warn:git:other-kind', 'scope:git:repo-10', 'gen:git:repo-10:g5',
			'terraform_state_warning', 'cloud_infra', 'warn:git:other', 'git', 'warn:git:other',
			now(), now(), FALSE,
			jsonb_build_object(
				'warning_kind', 'state_in_vcs',
				'reason', 'ignored_for_git_scope',
				'repo_id', 'repository:r_10',
				'source_path', 'env/backend.tf'
			)
		)`,
		// Bulk non-warning cloud_infra facts grow the pruned leaf past
		// the planner's seqscan/index indifference point, so the skewed
		// plan honestly exercises fact_records_terraform_state_warning_idx
		// (at production leaf sizes the index-only scan wins on cost).
		`INSERT INTO fact_records (
			fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
		)
		SELECT
			'fact:cloud-bulk-' || g,
			'state_snapshot:s3:loc-1',
			'terraform_state:state_snapshot:s3:loc-1:lin-1:serial:5',
			'terraform_state_resource', fact_domain_family('terraform_state_resource'),
			'bulk:' || g, 'terraform_state', 'bulk:' || g,
			now() - (g || ' seconds')::interval, now(), FALSE, '{}'::jsonb
		FROM generate_series(1, 30000) AS g`,
		`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`,
	}
	for i, stmt := range stmts {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed statement %d failed: %v", i, err)
		}
	}
}

func explainRecentWarnings(t *testing.T, ctx context.Context, database *sql.DB, shippedSQL string, limit int, forceGeneric bool) recentWarningsPlanNode {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if forceGeneric {
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("SET plan_cache_mode = force_generic_plan: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()
	}
	if _, err := conn.ExecContext(ctx, "PREPARE recent_warnings_plan_probe(int) AS "+shippedSQL); err != nil {
		t.Fatalf("PREPARE recent_warnings_plan_probe: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE recent_warnings_plan_probe") }()

	var raw string
	if err := conn.QueryRowContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE recent_warnings_plan_probe(%d)", limit)).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN ANALYZE (generic=%t): %v", forceGeneric, err)
	}
	var payload []struct {
		Plan recentWarningsPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload) == 0 {
		t.Fatalf("decode EXPLAIN JSON (generic=%t): %v\n%s", forceGeneric, err, raw)
	}
	return payload[0].Plan
}

func assertRecentWarningsPlan(t *testing.T, plan recentWarningsPlanNode, label string, maxBuffers int64) {
	t.Helper()
	var usesWarningIdx bool
	var warningIdxLoops float64
	plan.walk(func(node recentWarningsPlanNode) {
		if node.IndexName == terraformStateWarningIndexName {
			usesWarningIdx = true
			warningIdxLoops += node.ActualLoops
		}
		if node.IndexName == "fact_records_scope_generation_idx" {
			t.Errorf("%s: plan scanned fact_records_scope_generation_idx (loops=%.0f)", label, node.ActualLoops)
		}
		if node.NodeType == "Seq Scan" && node.RelationName == "fact_records" {
			t.Errorf("%s: plan performed Seq Scan on fact_records (loops=%.0f)", label, node.ActualLoops)
		}
	})
	if !usesWarningIdx {
		t.Errorf("%s: plan did not use %s", label, terraformStateWarningIndexName)
	}
	if warningIdxLoops != 1 {
		t.Errorf("%s: %s looped %.0f times, want 1 (must not re-probe per scope)", label, terraformStateWarningIndexName, warningIdxLoops)
	}
	buffers := plan.SharedHitBlocks + plan.SharedReadBlocks
	if buffers > maxBuffers {
		t.Errorf("%s: root shared buffers = %d, want <= %d", label, buffers, maxBuffers)
	}
	t.Logf("%s: rows=%.0f shared_buffers=%d (budget %d) warning_idx_loops=%.0f", label, plan.ActualRows, buffers, maxBuffers, warningIdxLoops)
}

func queryWarningsWithSQL(t *testing.T, ctx context.Context, database *sql.DB, query string, limit int) []tfstate.LocatorWarning {
	t.Helper()
	rows, err := database.QueryContext(ctx, query, limit)
	if err != nil {
		t.Fatalf("query warnings: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := []tfstate.LocatorWarning{}
	for rows.Next() {
		var w tfstate.LocatorWarning
		var observed sql.NullTime
		if err := rows.Scan(
			&w.SafeLocatorHash, &w.BackendKind, &w.WarningKind, &w.Reason,
			&w.Severity, &w.Actionability, &w.Source, &w.SourceHandle,
			&w.GenerationID, &observed,
		); err != nil {
			t.Fatalf("scan warning row: %v", err)
		}
		if observed.Valid {
			w.ObservedAt = observed.Time.UTC()
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err(): %v", err)
	}
	return out
}

// TestTerraformStateRecentWarningsIndexPlanAndEquivalenceLive is the #12029
// disposable PostgreSQL 18 proof: migration 417 builds
// fact_records_terraform_state_warning_idx CONCURRENTLY, the production
// ReadTerraformStateAdminEvidence recent-warnings statement scans that partial
// index once (under both auto and force_generic_plan, never scanning
// fact_records_scope_generation_idx or Seq Scanning fact_records), and produces
// byte-identical rows (0/0 EXCEPT ALL and reflect.DeepEqual) against the
// pre-change unfenced query across empty state, active + superseded
// generations, rank-cap > 50, and Git unresolved_backend_expression warnings.
func TestTerraformStateRecentWarningsIndexPlanAndEquivalenceLive(t *testing.T) {
	ctx, database := openRecentWarningsLiveDB(t)
	assertTerraformStateWarningIndexValid(t, ctx, database)

	capture := &capturingSQLDBQueryer{db: database}
	emptyEvidence, err := statestore.ReadTerraformStateAdminEvidence(ctx, capture, tfstate.MaxRecentWarnings, time.Time{})
	if err != nil {
		t.Fatalf("ReadTerraformStateAdminEvidence(empty) error = %v", err)
	}
	if len(capture.queries) != 2 {
		t.Fatalf("ReadTerraformStateAdminEvidence issued %d queries, want 2", len(capture.queries))
	}
	shippedSQL := capture.queries[1]
	oracleSQL, err := derivePreChangeRecentWarningsOracle(shippedSQL)
	if err != nil {
		t.Fatalf("derivePreChangeRecentWarningsOracle() error = %v", err)
	}

	t.Run("empty_state", func(t *testing.T) {
		want := queryWarningsWithSQL(t, ctx, database, oracleSQL, tfstate.MaxRecentWarnings)
		if len(emptyEvidence.RecentWarnings) != 0 || len(want) != 0 {
			t.Fatalf("empty state returned got=%d want=%d, want 0/0", len(emptyEvidence.RecentWarnings), len(want))
		}
		assertRecentWarningsPlan(t, explainRecentWarnings(t, ctx, database, shippedSQL, tfstate.MaxRecentWarnings, false), "empty/auto", 50)
	})

	seedRecentWarningsSkewFixture(t, ctx, database)

	t.Run("plan_guard_auto_and_generic", func(t *testing.T) {
		for _, generic := range []bool{false, true} {
			label := "skewed/auto"
			if generic {
				label = "skewed/force_generic_plan"
			}
			plan := explainRecentWarnings(t, ctx, database, shippedSQL, tfstate.MaxRecentWarnings, generic)
			assertRecentWarningsPlan(t, plan, label, 200)
		}
	})

	t.Run("row_set_equivalence_and_contract", func(t *testing.T) {
		var prodMinusOracle, oracleMinusProd int
		exceptSQL := fmt.Sprintf(`
WITH prod_res AS (%s),
     oracle_res AS (%s)
SELECT
    (SELECT count(*) FROM (SELECT * FROM prod_res EXCEPT ALL SELECT * FROM oracle_res) a),
    (SELECT count(*) FROM (SELECT * FROM oracle_res EXCEPT ALL SELECT * FROM prod_res) b)
`, shippedSQL, oracleSQL)
		if err := database.QueryRowContext(ctx, exceptSQL, tfstate.MaxRecentWarnings).Scan(&prodMinusOracle, &oracleMinusProd); err != nil {
			t.Fatalf("EXCEPT ALL equivalence query failed: %v", err)
		}
		if prodMinusOracle != 0 || oracleMinusProd != 0 {
			t.Fatalf("EXCEPT ALL drift: prod-oracle=%d oracle-prod=%d", prodMinusOracle, oracleMinusProd)
		}

		evidence, err := statestore.ReadTerraformStateAdminEvidence(ctx, &capturingSQLDBQueryer{db: database}, tfstate.MaxRecentWarnings, time.Time{})
		if err != nil {
			t.Fatalf("ReadTerraformStateAdminEvidence(skewed) error = %v", err)
		}
		want := queryWarningsWithSQL(t, ctx, database, oracleSQL, tfstate.MaxRecentWarnings)
		if !reflect.DeepEqual(evidence.RecentWarnings, want) {
			t.Fatalf("decoded rows mismatch: len(got)=%d len(want)=%d", len(evidence.RecentWarnings), len(want))
		}
		// 50 capped on loc-1 + 7*3 on loc-2..loc-8 + 5*2 git warnings = 81 rows.
		if len(evidence.RecentWarnings) != 81 {
			t.Fatalf("len(got) = %d, want 81", len(evidence.RecentWarnings))
		}
		var loc1Count, supersededCount, gitCount int
		for _, row := range evidence.RecentWarnings {
			if row.SafeLocatorHash == "loc-1" {
				loc1Count++
			}
			if strings.HasSuffix(row.GenerationID, ":serial:2") || strings.HasSuffix(row.GenerationID, ":g3") {
				supersededCount++
			}
			if row.BackendKind == "git" {
				gitCount++
				if row.WarningKind != "unresolved_backend_expression" {
					t.Fatalf("unexpected non-unresolved git warning leaked: %+v", row)
				}
			}
		}
		if loc1Count != tfstate.MaxRecentWarnings {
			t.Fatalf("loc-1 warning count = %d, want capped %d", loc1Count, tfstate.MaxRecentWarnings)
		}
		if supersededCount == 0 {
			t.Fatal("expected warnings from superseded generations (generation-blind contract)")
		}
		if gitCount != 10 {
			t.Fatalf("git warning count = %d, want 10 (5 repos x 2 generations)", gitCount)
		}
	})
}
