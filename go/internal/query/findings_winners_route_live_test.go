// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type winnersRouteExplainDoc struct {
	PlanningTime  float64 `json:"Planning Time"`
	ExecutionTime float64 `json:"Execution Time"`
	Plan          struct {
		SharedHitBlocks  int64 `json:"Shared Hit Blocks"`
		SharedReadBlocks int64 `json:"Shared Read Blocks"`
	} `json:"Plan"`
	JIT *struct {
		Functions int `json:"Functions"`
	} `json:"JIT"`
}

func openFindingsWinnersRouteLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn, optIn := os.Getenv("ESHU_POSTGRES_TEST_DSN"), os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if strings.TrimSpace(dsn) == "" {
		dsn = os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN")
		optIn = os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE")
	}
	if strings.TrimSpace(dsn) == "" {
		dsn = os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN")
		optIn = os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE")
	}
	ctx, database := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 4*time.Minute)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return ctx, database
}

// TestFindingsWinnersRouteParityLive exercises PostgresFindingStore{ReadFromWinners: true}
// (RouteWinners -> BuildListFindingsFromWinnersQuery) end-to-end against a disposable
// PG18 instance while migration 358's finding write-stop remains armed, asserting
// byte-identical results with ListFindingsFromWinnersQuery across ecosystem case-fold,
// advisory_id, subject_digest, repository+severity ordering, keyset cursors, and expiry.
func TestFindingsWinnersRouteParityLive(t *testing.T) {
	ctx, database := openFindingsWinnersRouteLiveDB(t)
	readAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	seedFindingsWinnersRouteParityCorpus(t, ctx, database, readAt)

	store := impact.PostgresFindingStore{
		DB:              database,
		ReadFromWinners: true,
		Now:             func() time.Time { return readAt },
	}
	cases := []struct {
		name    string
		filter  impact.FindingFilter
		wantIDs []string
	}{
		{"pypi_active_priority_desc", impact.FindingFilter{Ecosystem: "pypi", Sort: "priority_score_desc", Limit: 10}, []string{"finding:r2", "finding:r4"}},
		{"repo_and_severity_critical", impact.FindingFilter{RepositoryID: "repository:route:alpha", Severity: "critical", Sort: "priority_score_desc", Limit: 10}, []string{"finding:r1"}},
		{"ecosystem_case_fold", impact.FindingFilter{Ecosystem: "NPM", Sort: "finding_id", Limit: 10}, []string{"finding:r1"}},
		{"ecosystem_miss", impact.FindingFilter{Ecosystem: "cargo", Limit: 10}, nil},
		{"advisory_id", impact.FindingFilter{AdvisoryID: "GHSA-r1-2026", Limit: 10}, []string{"finding:r1"}},
		{"subject_digest", impact.FindingFilter{SubjectDigest: "sha256:r1route", Limit: 10}, []string{"finding:r1"}},
		{"cursor_priority_score_desc", impact.FindingFilter{RepositoryID: "repository:route:alpha", Sort: "priority_score_desc", AfterFindingID: "finding:r2", Limit: 10}, []string{"finding:r1"}},
		{"suppressed_include_live_and_expired", impact.FindingFilter{Ecosystem: "pypi", IncludeSuppressed: true, Sort: "finding_id", Limit: 10}, []string{"finding:r2", "finding:r3", "finding:r4"}},
		{"suppressed_ignored_only", impact.FindingFilter{RepositoryID: "repository:route:beta", SuppressionState: "ignored", IncludeSuppressed: true, Limit: 10}, []string{"finding:r3"}},
		{"suppressed_expired_only", impact.FindingFilter{RepositoryID: "repository:route:beta", SuppressionState: "expired", IncludeSuppressed: true, Limit: 10}, []string{"finding:r4"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.ListSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil {
				t.Fatalf("ListSupplyChainImpactFindings: %v", err)
			}
			want := scanStaticWinnersFindingRows(t, ctx, database, tc.filter, readAt)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("RouteWinners vs ListFindingsFromWinnersQuery mismatch:\ngot:  %s\nwant: %s", gotJSON, wantJSON)
			}
			gotIDs := make([]string, 0, len(got))
			for _, row := range got {
				gotIDs = append(gotIDs, row.FindingID)
			}
			if strings.Join(gotIDs, ",") != strings.Join(tc.wantIDs, ",") {
				t.Fatalf("got IDs %v, want %v", gotIDs, tc.wantIDs)
			}
		})
	}

	t.Run("only_eol_skips_non_eol_prefix", func(t *testing.T) {
		const (
			eolScope = "git-repository-scope:repository:route_eol"
			eolGen   = "gen:route_eol"
			eolRepo  = "repository:route_eol"
			eolImage = "ghcr.io/example/route-eol:1"
		)
		seedWinnersDefaultActiveScope(t, ctx, database, eolScope, "git_repository", eolGen, readAt)
		findings := make([]supplychaincore.SupplyChainImpactFinding, 0, 6)
		for i := range 4 {
			cve := fmt.Sprintf("CVE-2026-990%d", i+1)
			findings = append(findings, supplychaincore.SupplyChainImpactFinding{
				CVEID: cve, AdvisoryID: cve, PackageID: fmt.Sprintf("pkg:npm/prefix-%d@1.0.0", i+1),
				Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
				Status: supplychaincore.SupplyChainImpactAffectedExact, CVSSScore: 9.0, PriorityScore: 95 - i,
				PriorityBucket: "critical", RepositoryID: eolRepo, ImageRef: eolImage, DetectionProfile: supplychaincore.DetectionProfilePrecise,
			})
		}
		findings = append(findings,
			supplychaincore.SupplyChainImpactFinding{
				CVEID: "CVE-2017-5638", AdvisoryID: "CVE-2017-5638", PackageID: "pkg:maven/struts@2.3.30",
				Ecosystem: "maven", ObservedVersion: "2.3.30", MatchReason: "maven_range_match",
				Status: supplychaincore.SupplyChainImpactAffectedExact, CVSSScore: 8.5, PriorityScore: 85,
				PriorityBucket: "high", RepositoryID: eolRepo, ImageRef: eolImage, DetectionProfile: supplychaincore.DetectionProfilePrecise,
				EOLRisk: &supplychainmodel.EOLRisk{Status: "eol", Product: "struts", Cycle: "2.3"},
			},
			supplychaincore.SupplyChainImpactFinding{
				AdvisoryID: "eol:java:8", PackageID: "eol:java:" + eolRepo + ":8",
				Ecosystem: "java", ObservedVersion: "8", MatchReason: "eol_lifecycle_eol",
				Status: supplychaincore.SupplyChainImpactPossiblyAffected, PriorityScore: 80,
				PriorityBucket: "high", RepositoryID: eolRepo, ImageRef: eolImage, DetectionProfile: supplychaincore.DetectionProfilePrecise,
			},
		)
		writer := supplychaincore.PostgresSupplyChainImpactWriter{
			DB: storagepostgres.SupplyChainImpactBeginner{Beginner: storagepostgres.SQLDB{DB: database}}, Now: func() time.Time { return readAt },
		}
		if _, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
			FencingToken: 1, IntentID: "intent:route:only-eol", ScopeID: eolScope, GenerationID: eolGen,
			SourceSystem: "vulnerability_intelligence", Cause: "#12310 OnlyEOL route live proof", Findings: findings,
		}); err != nil {
			t.Fatalf("WriteSupplyChainImpactFindings: %v", err)
		}
		backfill := storagepostgres.SupplyChainImpactSupportsBackfill{DB: storagepostgres.SQLDB{DB: database}, ChunkSize: 100}
		for step, completed := 0, false; step < 20 && !completed; step++ {
			report, err := backfill.RunStep(ctx)
			if err != nil {
				t.Fatalf("supports backfill step %d: %v", step, err)
			}
			completed = report.Complete
			if step == 19 && !completed {
				t.Fatal("supports backfill did not reach completion")
			}
		}
		if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).RebuildAllWinners(ctx); err != nil {
			t.Fatalf("RebuildAllWinners: %v", err)
		}
		if prefix, err := store.ListSupplyChainImpactFindings(ctx, impact.FindingFilter{
			RepositoryID: eolRepo, Sort: "priority_score_desc", Limit: 2,
		}); err != nil || len(prefix) != 2 || prefix[0].AdvisoryID != "CVE-2026-9901" || prefix[1].AdvisoryID != "CVE-2026-9902" {
			t.Fatalf("non-EOL prefix probe = (%+v, %v), want top-2 non-EOL CVEs", prefix, err)
		}
		for _, tc := range []struct {
			name   string
			filter impact.FindingFilter
		}{
			{"winners", impact.FindingFilter{RepositoryID: eolRepo, Sort: "priority_score_desc", Limit: 2, OnlyEOL: true}},
			{"winners_supplement", impact.FindingFilter{RepositoryID: eolRepo, DetectionProfile: impact.ProfilePrecise, Sort: "priority_score_desc", Limit: 2, OnlyEOL: true}},
			{"supports_grant", impact.FindingFilter{RepositoryID: eolRepo, AllowedScopeIDs: []string{eolScope}, Sort: "priority_score_desc", Limit: 2, OnlyEOL: true}},
			{"supports_image", impact.FindingFilter{ImageRef: eolImage, Sort: "priority_score_desc", Limit: 2, OnlyEOL: true}},
		} {
			rows, err := store.ListSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil || len(rows) != 2 || rows[0].AdvisoryID != "CVE-2017-5638" || rows[0].EOLRisk == nil || rows[0].EOLRisk.Status != "eol" || rows[1].AdvisoryID != "eol:java:8" {
				t.Fatalf("%s OnlyEOL = (%+v, %v), want [CVE-2017-5638(eol) eol:java:8]", tc.name, rows, err)
			}
		}
		legacy := impact.PostgresFindingStore{DB: database, ReadFromWinners: false, Now: func() time.Time { return readAt }}
		if rows, err := legacy.ListSupplyChainImpactFindings(ctx, impact.FindingFilter{
			RepositoryID: eolRepo, Sort: "priority_score_desc", Limit: 2, OnlyEOL: true,
		}); err != nil || len(rows) != 0 {
			t.Fatalf("legacy armed OnlyEOL = (len=%d, err=%v), want (0, nil)", len(rows), err)
		}
	})
}

func seedFindingsWinnersRouteParityCorpus(t *testing.T, ctx context.Context, database *sql.DB, readAt time.Time) {
	t.Helper()
	futureExp := readAt.Add(24 * time.Hour)
	pastExp := readAt.Add(-24 * time.Hour)

	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
	canonical_key, winner_fact_id, winner_scope_id, owner_scope_id, finding_id,
	cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref,
	impact_status, ecosystem, detection_profile, observed_version, match_reason,
	severity_bucket, priority_bucket, priority_score, suppression_state, suppression_expires_at,
	source_confidence, payload, materialized_at
) VALUES
	('key:r1', 'fact:r1', 'git-repository-scope:repository:route:alpha', 'git-repository-scope:repository:route:alpha', 'finding:r1',
	 'CVE-2026-1001', 'GHSA-r1-2026', 'pkg:npm/alpha@1.0.0', 'repository:route:alpha', 'sha256:r1route', '',
	 'affected_exact', 'npm', 'precise', '1.0.0', 'npm_semver_affected_range',
	 'critical', 'critical', 90, 'active', NULL, 'observed',
	 '{"finding_id":"finding:r1","cve_id":"CVE-2026-1001","advisory_id":"GHSA-r1-2026","package_id":"pkg:npm/alpha@1.0.0","ecosystem":"npm","repository_id":"repository:route:alpha","subject_digest":"sha256:r1route","impact_status":"affected_exact","priority_score":90,"priority_bucket":"critical","detection_profile":"precise"}'::jsonb,
	 NOW()),
	('key:r2', 'fact:r2', 'git-repository-scope:repository:route:alpha', 'git-repository-scope:repository:route:alpha', 'finding:r2',
	 'CVE-2026-1002', '', 'pkg:pypi/beta@2.0.0', 'repository:route:alpha', '', '',
	 'affected_exact', 'pypi', 'precise', '2.0.0', 'pypi_affected_range',
	 'high', 'high', 95, 'active', NULL, 'observed',
	 '{"finding_id":"finding:r2","cve_id":"CVE-2026-1002","package_id":"pkg:pypi/beta@2.0.0","ecosystem":"pypi","repository_id":"repository:route:alpha","impact_status":"affected_exact","priority_score":95,"priority_bucket":"high","detection_profile":"precise"}'::jsonb,
	 NOW()),
	('key:r3', 'fact:r3', 'git-repository-scope:repository:route:beta', 'git-repository-scope:repository:route:beta', 'finding:r3',
	 'CVE-2026-1003', '', 'pkg:npm/gamma@1.0.0', 'repository:route:beta', '', '',
	 'affected_exact', 'pypi', 'comprehensive', '1.0.0', 'sbom_affected_range',
	 'medium', 'medium', 80, 'ignored', $1, 'inferred',
	 '{"finding_id":"finding:r3","cve_id":"CVE-2026-1003","package_id":"pkg:npm/gamma@1.0.0","ecosystem":"pypi","repository_id":"repository:route:beta","impact_status":"affected_exact","priority_score":80,"priority_bucket":"medium","detection_profile":"comprehensive"}'::jsonb,
	 NOW()),
	('key:r4', 'fact:r4', 'git-repository-scope:repository:route:beta', 'git-repository-scope:repository:route:beta', 'finding:r4',
	 'CVE-2026-1004', '', 'pkg:pypi/delta@1.0.0', 'repository:route:beta', '', '',
	 'affected_exact', 'pypi', 'comprehensive', '1.0.0', 'sbom_affected_range',
	 'low', 'low', 60, 'ignored', $2, 'inferred',
	 '{"finding_id":"finding:r4","cve_id":"CVE-2026-1004","package_id":"pkg:pypi/delta@1.0.0","ecosystem":"pypi","repository_id":"repository:route:beta","impact_status":"affected_exact","priority_score":60,"priority_bucket":"low","detection_profile":"comprehensive"}'::jsonb,
	 NOW())`, futureExp, pastExp); err != nil {
		t.Fatalf("seed parity winners: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("analyze parity winners: %v", err)
	}
}

func scanStaticWinnersFindingRows(t *testing.T, ctx context.Context, database *sql.DB, filter impact.FindingFilter, readAt time.Time) []impact.FindingRow {
	t.Helper()
	args := []any{
		impact.FindingFactKind,
		filter.CVEID, filter.PackageID, filter.RepositoryID, filter.SubjectDigest,
		filter.Status, filter.AdvisoryID, filter.Ecosystem,
		filter.ServiceID, filter.WorkloadID, filter.Environment,
		filter.Severity, filter.DetectionProfile, filter.PriorityBucket,
		filter.MinPriorityScore, filter.ImageRef, filter.AfterFindingID,
		impact.NormalizeSort(filter.Sort), filter.Limit,
		filter.SuppressionState, filter.IncludeSuppressed,
		"{}", "{}", readAt,
		false, "", "", "", "", "{}",
		filter.KEV, filter.Reachability,
	}
	rows, err := database.QueryContext(ctx, impact.ListFindingsFromWinnersQuery, args...)
	if err != nil {
		t.Fatalf("query ListFindingsFromWinnersQuery: %v", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]impact.FindingRow, 0, filter.Limit)
	for rows.Next() {
		var factID, sourceConfidence string
		var payloadBytes []byte
		if err := rows.Scan(&factID, &sourceConfidence, &payloadBytes); err != nil {
			t.Fatalf("scan static winners row: %v", err)
		}
		row, err := impact.DecodeFindingRow(factID, sourceConfidence, payloadBytes)
		if err != nil {
			t.Fatalf("decode static winners row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate static winners rows: %v", err)
	}
	return out
}

// TestFindingsWinnersRouteCompositeIndexAndGenericPlanLive verifies migration 451's
// composite index under plan_cache_mode=force_generic_plan on 25k winners rows,
// asserting Index Scan, zero Sort, zero Seq Scan, and zero JIT for BuildListFindingsFromWinnersQuery
// across top-page and keyset-cursor queries as well as before/after latency.
func TestFindingsWinnersRouteCompositeIndexAndGenericPlanLive(t *testing.T) {
	ctx, database := openFindingsWinnersRouteLiveDB(t)
	readAt := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	var hasIndex bool
	if err := database.QueryRowContext(ctx, `
SELECT EXISTS (
	SELECT 1 FROM pg_indexes
	WHERE schemaname = 'public'
	  AND tablename = 'supply_chain_impact_canonical_winners'
	  AND indexname = 'supply_chain_impact_winners_repo_severity_priority_idx'
)`).Scan(&hasIndex); err != nil || !hasIndex {
		t.Fatalf("composite index supply_chain_impact_winners_repo_severity_priority_idx missing: exists=%t err=%v", hasIndex, err)
	}

	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
	canonical_key, winner_fact_id, winner_scope_id, owner_scope_id, finding_id,
	cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref,
	impact_status, ecosystem, detection_profile, observed_version, match_reason,
	severity_bucket, priority_bucket, priority_score, suppression_state,
	source_confidence, payload, materialized_at
)
SELECT
	'key:scale:' || i,
	'fact:scale:' || i,
	'git-repository-scope:' || CASE WHEN i <= 800 THEN 'repository:route:hot' ELSE 'repository:route:cold:' || (i % 500) END,
	'git-repository-scope:' || CASE WHEN i <= 800 THEN 'repository:route:hot' ELSE 'repository:route:cold:' || (i % 500) END,
	'finding:scale:' || lpad(i::text, 5, '0'),
	'CVE-2026-' || (10000 + i),
	'',
	'pkg:npm/scale-' || (i % 200) || '@1.0.0',
	CASE WHEN i <= 800 THEN 'repository:route:hot' ELSE 'repository:route:cold:' || (i % 500) END,
	'', '', 'affected_exact', 'npm', 'precise', '1.0.0', 'npm_semver_affected_range',
	CASE WHEN i <= 600 THEN 'critical' ELSE 'high' END,
	CASE WHEN i <= 600 THEN 'critical' ELSE 'high' END,
	100 - (i % 25), 'active', 'observed',
	jsonb_build_object('finding_id', 'finding:scale:' || lpad(i::text, 5, '0'), 'priority_score', 100 - (i % 25)),
	NOW()
FROM generate_series(1, 25000) AS i`); err != nil {
		t.Fatalf("seed 25k winners rows: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("analyze 25k winners: %v", err)
	}

	store := impact.PostgresFindingStore{DB: database, ReadFromWinners: true, Now: func() time.Time { return readAt }}
	cases := []struct {
		name              string
		filter            impact.FindingFilter
		wantCompositeIdx  bool
		forbidExplicitSrt bool
	}{
		{
			name:              "many_critical_repo",
			filter:            impact.FindingFilter{RepositoryID: "repository:route:hot", Severity: "critical", Sort: "priority_score_desc", Limit: 51},
			wantCompositeIdx:  true,
			forbidExplicitSrt: true,
		},
		{
			name:              "many_critical_cursor",
			filter:            impact.FindingFilter{RepositoryID: "repository:route:hot", Severity: "critical", Sort: "priority_score_desc", AfterFindingID: "finding:scale:00050", Limit: 51},
			wantCompositeIdx:  true,
			forbidExplicitSrt: true,
		},
		{
			name:              "zero_critical_repo",
			filter:            impact.FindingFilter{RepositoryID: "repository:route:none", Severity: "critical", Sort: "priority_score_desc", Limit: 51},
			wantCompositeIdx:  true,
			forbidExplicitSrt: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.ListSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil {
				t.Fatalf("ListSupplyChainImpactFindings: %v", err)
			}
			want := scanStaticWinnersFindingRows(t, ctx, database, tc.filter, readAt)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("parity mismatch:\ngot:  %s\nwant: %s", gotJSON, wantJSON)
			}

			newSQL, _ := impact.BuildListFindingsFromWinnersQuery(tc.filter, readAt)
			execNew := formatRouteWinnersExec("after_"+tc.name, tc.filter, readAt)
			execOld := formatLegacyWinnersExec("before_"+tc.name, tc.filter, readAt)
			afterPlan, afterExecMS, afterHit := measureWinnersRouteGenericPlan(t, ctx, database, false, "after_"+tc.name, "PREPARE after_"+tc.name+" AS "+newSQL, execNew)
			beforePlan, beforeExecMS, beforeHit := measureWinnersRouteGenericPlan(t, ctx, database, true, "before_"+tc.name, "PREPARE before_"+tc.name+legacyRoutePrepareTypes+" AS "+impact.ListFindingsFromWinnersQuery, execOld)

			if strings.Contains(afterPlan, "Seq Scan on supply_chain_impact_canonical_winners") {
				t.Fatalf("%s unexpected Seq Scan on supply_chain_impact_canonical_winners in AFTER plan:\n%s", tc.name, afterPlan)
			}
			if strings.Contains(afterPlan, "JIT:") {
				t.Fatalf("%s unexpected JIT in AFTER plan:\n%s", tc.name, afterPlan)
			}
			if tc.wantCompositeIdx && !strings.Contains(afterPlan, "supply_chain_impact_winners_repo_severity_priority_idx") {
				t.Fatalf("%s expected Index Scan on composite index:\n%s", tc.name, afterPlan)
			}
			if tc.forbidExplicitSrt && strings.Contains(afterPlan, "Sort") {
				t.Fatalf("%s unexpected Sort node in AFTER plan:\n%s", tc.name, afterPlan)
			}
			t.Logf("%s generic_plan before_exec=%.3fms (shared_hit=%d) after_exec=%.3fms (shared_hit=%d)\nBEFORE:\n%s\nAFTER:\n%s",
				tc.name, beforeExecMS, beforeHit, afterExecMS, afterHit, beforePlan, afterPlan)
		})
	}
}

const legacyRoutePrepareTypes = "(text, text, text, text, text, text, text, text, text, text, text, text, text, text, integer, text, text, text, integer, text, boolean, text[], text[], timestamptz, boolean, text, text, text, text, text[], text, text)"

func formatRouteWinnersExec(stmtName string, filter impact.FindingFilter, readAt time.Time) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	if filter.AfterFindingID != "" {
		return fmt.Sprintf("EXECUTE %s(%s::timestamptz, %s, %s, %s, %d)",
			stmtName, quote(readAt.UTC().Format(time.RFC3339Nano)),
			quote(filter.RepositoryID), quote(filter.Severity), quote(filter.AfterFindingID), filter.Limit)
	}
	return fmt.Sprintf("EXECUTE %s(%s::timestamptz, %s, %s, %d)",
		stmtName, quote(readAt.UTC().Format(time.RFC3339Nano)),
		quote(filter.RepositoryID), quote(filter.Severity), filter.Limit)
}

func formatLegacyWinnersExec(stmtName string, filter impact.FindingFilter, readAt time.Time) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return fmt.Sprintf(
		"EXECUTE %s(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %d, %s, %s, %s, %d, %s, %t, '{}'::text[], '{}'::text[], %s::timestamptz, false, '', '', '', '', '{}'::text[], %s, %s)",
		stmtName,
		quote(impact.FindingFactKind), quote(filter.CVEID), quote(filter.PackageID), quote(filter.RepositoryID),
		quote(filter.SubjectDigest), quote(filter.Status), quote(filter.AdvisoryID), quote(filter.Ecosystem),
		quote(filter.ServiceID), quote(filter.WorkloadID), quote(filter.Environment), quote(filter.Severity),
		quote(filter.DetectionProfile), quote(filter.PriorityBucket), filter.MinPriorityScore,
		quote(filter.ImageRef), quote(filter.AfterFindingID), quote(impact.NormalizeSort(filter.Sort)), filter.Limit,
		quote(filter.SuppressionState), filter.IncludeSuppressed, quote(readAt.UTC().Format(time.RFC3339Nano)),
		quote(filter.KEV), quote(filter.Reachability),
	)
}

func measureWinnersRouteGenericPlan(t *testing.T, ctx context.Context, database *sql.DB, dropCompositeIndex bool, stmtName, prepareSQL, executeSQL string) (string, float64, int64) {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx (%s): %v", stmtName, err)
	}
	defer func() {
		_, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName)
		_ = tx.Rollback()
	}()
	if dropCompositeIndex {
		if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS supply_chain_impact_winners_repo_severity_priority_idx"); err != nil {
			t.Fatalf("drop composite idx: %v", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	if _, err := tx.ExecContext(ctx, prepareSQL); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}

	const reps = 5
	times := make([]float64, 0, reps)
	var last winnersRouteExplainDoc
	for i := range reps + 1 {
		var raw []byte
		if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+executeSQL).Scan(&raw); err != nil {
			t.Fatalf("explain json %s: %v", stmtName, err)
		}
		var docs []winnersRouteExplainDoc
		if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
			t.Fatalf("decode explain json %s: %v len=%d", stmtName, err, len(docs))
		}
		if i > 0 {
			times = append(times, docs[0].ExecutionTime)
			last = docs[0]
		}
	}
	sort.Float64s(times)

	rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+executeSQL)
	if err != nil {
		t.Fatalf("explain text %s: %v", stmtName, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, "  "+line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain lines: %v", err)
	}
	return strings.Join(lines, "\n"), times[len(times)/2], last.Plan.SharedHitBlocks
}
