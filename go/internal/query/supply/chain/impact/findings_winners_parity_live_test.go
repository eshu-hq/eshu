// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10880 slice 2 disposable PostgreSQL 18 proof that the winners-payload list read (migration 331 stored payload, no fact_records payload join) returns byte-identical FindingRow pages to the legacy fact read across the grouped-inventory seed: unfiltered, precise profile, priority sorts, cursor paging, suppressed inclusion with live and expired operator suppressions, and scoped-token repository and scope grants; reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgmigrations "github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestFindingsWinnersPayloadParityLive proves the #10880 slice-2
// reader switch: for every filter below the winners read returns
// exactly the rows the legacy fact read returns, including the
// operator-suppression overlay (live and expired) and scoped-token
// grants (served since #10880 PR-B2a from the per-support table), even
// though it never joins fact_records for payloads.
func TestFindingsWinnersPayloadParityLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	// The winners build reads the supports table, so fill it with the real
	// backfill before the rebuild; granted calls read it too.
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	legacy := PostgresFindingStore{DB: database, ReadFromWinners: false}
	winners := PostgresFindingStore{DB: database, ReadFromWinners: true}
	// The store requires a selector; the seed's status serves as the
	// broad one so each case varies only its named dimension.
	filters := map[string]FindingFilter{
		"unfiltered":                 {Limit: 50, Status: "affected_exact"},
		"precise":                    {Limit: 50, Status: "affected_exact", DetectionProfile: ProfilePrecise},
		"comprehensive":              {Limit: 50, Status: "affected_exact", DetectionProfile: ProfileComprehensive},
		"priority_desc":              {Limit: 50, Status: "affected_exact", Sort: "priority_score_desc"},
		"priority_asc":               {Limit: 50, Status: "affected_exact", Sort: "priority_score_asc"},
		"cursor":                     {Limit: 2, Status: "affected_exact", Sort: "priority_score_desc"},
		"cursor_priority_desc_page2": {Limit: 50, Status: "affected_exact", Sort: "priority_score_desc", AfterFindingID: "finding:f1"},
		"cursor_priority_asc_page2":  {Limit: 50, Status: "affected_exact", Sort: "priority_score_asc", AfterFindingID: "finding:f5"},
		"cursor_finding_id_page2":    {Limit: 50, Status: "affected_exact", Sort: "finding_id", AfterFindingID: "finding:f2"},
		"repo_and_severity":          {Limit: 50, RepositoryID: "repository:r1", Severity: "critical", Sort: "priority_score_desc"},
		"repo_zero_critical":         {Limit: 50, RepositoryID: "repository:r2", Severity: "critical", Sort: "priority_score_desc"},
		"cve_id":                     {Limit: 50, CVEID: "CVE-2026-f1"},
		"package_id":                 {Limit: 50, PackageID: "pkg:npm/example-f3@1.0.0"},
		"ecosystem_miss":             {Limit: 50, Ecosystem: "NPM"},
		"priority_bucket":            {Limit: 50, PriorityBucket: "high"},
		"service_id":                 {Limit: 50, ServiceID: "service:a", Sort: "priority_score_desc"},
		"workload_id":                {Limit: 50, WorkloadID: "workload:w1"},
		"environment":                {Limit: 50, Environment: "prod"},
		"runtime_combo":              {Limit: 50, ServiceID: "service:a", WorkloadID: "workload:w1", Environment: "prod"},
		"include_suppressed":         {Limit: 50, Status: "affected_exact", IncludeSuppressed: true},
		"suppression_state":          {Limit: 50, Status: "affected_exact", SuppressionState: "expired", IncludeSuppressed: true},
		"scoped_repositories":        {Limit: 50, Status: "affected_exact", AllowedRepositoryIDs: []string{"repository:r1", "repository:r5"}},
		"scoped_scopes":              {Limit: 50, Status: "affected_exact", AllowedScopeIDs: []string{"git-repository-scope:repository:r2"}},
		"min_priority":               {Limit: 50, MinPriorityScore: 60},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			want, err := legacy.ListSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("legacy list: %v", err)
			}
			got, err := winners.ListSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("winners list: %v", err)
			}
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			if string(wantJSON) != string(gotJSON) {
				t.Fatalf("winners page differs from legacy page\nlegacy:  %s\nwinners: %s", wantJSON, gotJSON)
			}
		})
	}
}

// TestFindingsWinnersPayloadBackfillServesWithoutResweepLive is the
// #10880 P1-1 regression: migration 331 alone leaves pre-existing
// winner rows with payload '{}' and source_confidence 'unknown', and
// the slice-2 list read serves win.payload directly, so between
// deploy and the first post-deploy resweep the impact list would
// serve empty payloads. This proof recreates that post-331 state
// (typed winners built by a resweep, then the two new columns reset
// to their 331 defaults), applies ONLY the 332 backfill migration,
// and requires the winners read to match the legacy fact read
// without any resweep in between.
func TestFindingsWinnersPayloadBackfillServesWithoutResweepLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	// The winners build reads the supports table: fill it first so the
	// rebuild has winners for the 331 reset and the 332 migration to backfill.
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	// Recreate the exact state migration 331 leaves on an upgraded
	// deployment: every pre-existing winner row at the column defaults.
	if _, err := database.ExecContext(ctx, `
UPDATE supply_chain_impact_canonical_winners
SET payload = '{}'::jsonb, source_confidence = 'unknown'`); err != nil {
		t.Fatalf("reset winners payload columns: %v", err)
	}
	var empty int
	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE payload = '{}'::jsonb`).Scan(&empty); err != nil {
		t.Fatalf("count empty winner payloads: %v", err)
	}
	if empty == 0 {
		t.Fatal("seed produced no winners to backfill")
	}

	backfill := ""
	for _, def := range pgmigrations.BootstrapDefinitions() {
		if def.Name == "supply_chain_impact_winners_payload_backfill" {
			backfill = def.SQL
		}
	}
	if backfill == "" {
		t.Fatal("migration 332 supply_chain_impact_winners_payload_backfill not found in BootstrapDefinitions " +
			"(winners read would serve '{}' payloads until the first post-deploy resweep)")
	}
	if _, err := database.ExecContext(ctx, backfill); err != nil {
		t.Fatalf("apply backfill migration: %v", err)
	}
	// Idempotency: a replayed apply (untracked database, retried
	// bootstrap) must not disturb the filled rows.
	if _, err := database.ExecContext(ctx, backfill); err != nil {
		t.Fatalf("replay backfill migration: %v", err)
	}

	if err := database.QueryRowContext(ctx, `
SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE payload = '{}'::jsonb`).Scan(&empty); err != nil {
		t.Fatalf("recount empty winner payloads: %v", err)
	}
	if empty != 0 {
		t.Fatalf("%d winner rows still carry the '{}' default payload after the backfill", empty)
	}
	var wrongConfidence int
	if err := database.QueryRowContext(ctx, `
SELECT count(*)
FROM supply_chain_impact_canonical_winners AS w
JOIN fact_records AS fact ON fact.fact_id = w.winner_fact_id
WHERE w.source_confidence IS DISTINCT FROM fact.source_confidence`).Scan(&wrongConfidence); err != nil {
		t.Fatalf("count winner source_confidence mismatches: %v", err)
	}
	if wrongConfidence != 0 {
		t.Fatalf("%d winner rows carry a source_confidence other than their winner fact's", wrongConfidence)
	}

	// No resweep runs between the backfill and these reads: the page
	// payloads come from the backfilled winners rows alone.
	legacy := PostgresFindingStore{DB: database, ReadFromWinners: false}
	winners := PostgresFindingStore{DB: database, ReadFromWinners: true}
	for name, filter := range map[string]FindingFilter{
		"unfiltered":         {Limit: 50, Status: "affected_exact"},
		"include_suppressed": {Limit: 50, Status: "affected_exact", IncludeSuppressed: true},
		"suppression_state":  {Limit: 50, Status: "affected_exact", SuppressionState: "expired", IncludeSuppressed: true},
	} {
		t.Run(name, func(t *testing.T) {
			want, err := legacy.ListSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("legacy list: %v", err)
			}
			got, err := winners.ListSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				t.Fatalf("winners list: %v", err)
			}
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			if string(wantJSON) != string(gotJSON) {
				t.Fatalf("backfilled winners page differs from legacy page\nlegacy:  %s\nwinners: %s", wantJSON, gotJSON)
			}
		})
	}
}

// TestRouteWinnersCompositeIndexAndGenericPlanLive proves #12313 against
// live PostgreSQL 18: migration 451's composite index
// supply_chain_impact_winners_repo_severity_priority_idx is present,
// BuildListFindingsFromWinnersQuery runs clean across >10 repeated executions
// on one pooled connection under pgx.QueryExecModeCacheDescribe and prepared
// generic-plan execution, and EXPLAIN (ANALYZE, BUFFERS) uses the composite
// index with zero Seq Scan on supply_chain_impact_canonical_winners for both
// 0-match (r_zero_critical + severity='critical') and populated reads.
func TestRouteWinnersCompositeIndexAndGenericPlanLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)

	var indexExists bool
	if err := database.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM pg_indexes
  WHERE schemaname = 'public'
    AND tablename = 'supply_chain_impact_canonical_winners'
    AND indexname = 'supply_chain_impact_winners_repo_severity_priority_idx'
)`).Scan(&indexExists); err != nil {
		t.Fatalf("check migration 451 index: %v", err)
	}
	if !indexExists {
		t.Fatal("supply_chain_impact_winners_repo_severity_priority_idx missing after ApplyBootstrap")
	}

	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
  canonical_key, winner_fact_id, winner_scope_id, finding_id,
  priority_score, source_count, impact_status, ecosystem, severity_bucket,
  repository_id, owner_scope_id, cve_id, package_id, suppression_state,
  source_confidence, payload, materialized_at
)
SELECT
  'ck:bench:' || g,
  'fact:bench:' || g,
  'git-repository-scope:default',
  'finding:' || LPAD(g::text, 6, '0'),
  100 - (g % 100),
  1,
  'affected_exact',
  'npm',
  CASE
    WHEN g <= 50 THEN 'medium'
    WHEN g <= 650 THEN 'critical'
    ELSE (ARRAY['low','medium','high','critical'])[1 + (g % 4)]
  END,
  CASE
    WHEN g <= 50 THEN 'repository:r_zero_critical'
    WHEN g <= 650 THEN 'repository:r_many_critical'
    ELSE 'repository:r_' || (g % 200)
  END,
  '',
  'CVE-2026-' || g,
  'pkg:npm/bench-' || g || '@1.0.0',
  'active',
  'high',
  jsonb_build_object(
    'finding_id', 'finding:' || LPAD(g::text, 6, '0'),
    'cve_id', 'CVE-2026-' || g,
    'package_id', 'pkg:npm/bench-' || g || '@1.0.0',
    'impact_status', 'affected_exact',
    'severity_bucket', 'critical',
    'priority_score', 100 - (g % 100),
    'suppression_state', 'active'
  ),
  NOW()
FROM generate_series(1, 25000) AS g`); err != nil {
		t.Fatalf("seed canonical winners scale fixture: %v", err)
	}
	if _, err := database.ExecContext(ctx, `VACUUM ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("vacuum analyze canonical winners: %v", err)
	}
	if _, err := database.ExecContext(ctx, `VACUUM ANALYZE scanner_image_result_fact_associations`); err != nil {
		t.Fatalf("vacuum analyze associations: %v", err)
	}

	readAt := time.Now().UTC()
	zeroFilter := FindingFilter{
		RepositoryID: "repository:r_zero_critical",
		Severity:     "critical",
		Sort:         "priority_score_desc",
		Limit:        51,
	}
	manyFilter := FindingFilter{
		RepositoryID: "repository:r_many_critical",
		Severity:     "critical",
		Sort:         "priority_score_desc",
		Limit:        51,
	}

	store := PostgresFindingStore{DB: database, ReadFromWinners: true, Now: func() time.Time { return readAt }}
	if gotZero, err := store.ListSupplyChainImpactFindings(ctx, zeroFilter); err != nil {
		t.Fatalf("store zeroFilter list: %v", err)
	} else if len(gotZero) != 0 {
		t.Fatalf("store zeroFilter rows = %d, want 0", len(gotZero))
	}
	if gotMany, err := store.ListSupplyChainImpactFindings(ctx, manyFilter); err != nil {
		t.Fatalf("store manyFilter list: %v", err)
	} else if len(gotMany) != 51 {
		t.Fatalf("store manyFilter rows = %d, want 51", len(gotMany))
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire pooled conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	for name, tc := range map[string]struct {
		filter   FindingFilter
		wantRows int
	}{
		"zero_critical_repo": {zeroFilter, 0},
		"many_critical_repo": {manyFilter, 51},
	} {
		sqlText, bindArgs := BuildListFindingsFromWinnersQuery(tc.filter, readAt)
		cacheDescribeArgs := append([]any{pgx.QueryExecModeCacheDescribe}, bindArgs...)
		for i := range 12 {
			rows, err := conn.QueryContext(ctx, sqlText, cacheDescribeArgs...)
			if err != nil {
				t.Fatalf("%s CacheDescribe iter %d: %v", name, i+1, err)
			}
			count := 0
			for rows.Next() {
				count++
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				t.Fatalf("%s CacheDescribe iter %d rows.Err: %v", name, i+1, err)
			}
			_ = rows.Close()
			if count != tc.wantRows {
				t.Fatalf("%s CacheDescribe iter %d count = %d, want %d", name, i+1, count, tc.wantRows)
			}
		}

		// Capture EXPLAIN (ANALYZE, BUFFERS) under CacheDescribe (unnamed
		// protocol) and under real server-side prepared plan cache (>10 runs).
		explainSQL := "EXPLAIN (ANALYZE, BUFFERS) " + sqlText
		cacheDescribePlan := collectLiveExplainPlan(t, ctx, conn, explainSQL, cacheDescribeArgs...)
		t.Logf("%s [QueryExecModeCacheDescribe]:\n%s", name, cacheDescribePlan)

		stmtName := "plan_" + name
		if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+sqlText); err != nil {
			t.Fatalf("prepare %s: %v", stmtName, err)
		}
		execArgsSQL := fmt.Sprintf("EXECUTE %s('%s'::timestamptz, '%s', '%s', %d)",
			stmtName, readAt.Format(time.RFC3339Nano), tc.filter.RepositoryID, tc.filter.Severity, tc.filter.Limit)
		for i := range 11 {
			if _, err := conn.ExecContext(ctx, execArgsSQL); err != nil {
				t.Fatalf("execute %s iter %d: %v", stmtName, i+1, err)
			}
		}
		genericPlan := collectLiveExplainPlan(t, ctx, conn, "EXPLAIN (ANALYZE, BUFFERS) "+execArgsSQL)
		var customPlans, genericPlans int64
		if err := conn.QueryRowContext(ctx,
			"SELECT custom_plans, generic_plans FROM pg_prepared_statements WHERE name = $1", stmtName,
		).Scan(&customPlans, &genericPlans); err != nil {
			t.Fatalf("inspect pg_prepared_statements for %s: %v", stmtName, err)
		}
		_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
		t.Logf("%s [GenericPlan iter 12 custom_plans=%d generic_plans=%d]:\n%s", name, customPlans, genericPlans, genericPlan)
		if genericPlans == 0 {
			t.Fatalf("%s prepared statement stayed on custom plan (custom=%d generic=%d), expected generic plan transition", name, customPlans, genericPlans)
		}

		for label, plan := range map[string]string{
			"CacheDescribe": cacheDescribePlan,
			"GenericPlan12": genericPlan,
		} {
			if !strings.Contains(plan, "supply_chain_impact_winners_repo_severity_priority_idx") {
				t.Fatalf("%s (%s) did not use composite index supply_chain_impact_winners_repo_severity_priority_idx:\n%s", name, label, plan)
			}
			if strings.Contains(plan, "Seq Scan on supply_chain_impact_canonical_winners") {
				t.Fatalf("%s (%s) fell back to Seq Scan on supply_chain_impact_canonical_winners:\n%s", name, label, plan)
			}
		}
	}
}

func collectLiveExplainPlan(t *testing.T, ctx context.Context, conn *sql.Conn, explainSQL string, args ...any) string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, explainSQL, args...)
	if err != nil {
		t.Fatalf("run EXPLAIN: %v\nSQL:\n%s", err, explainSQL)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, fmt.Sprintf("  %s", line))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	return strings.Join(lines, "\n")
}
