// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	winnersDefaultScopeImpact = "scope:12095:impact"
	winnersDefaultGenImpact   = "gen:12095:impact"
	winnersDefaultScopeRepo   = "scope:12095:repo"
	winnersDefaultGenRepo     = "gen:12095:repo"
	winnersDefaultScopeVuln   = "scope:12095:vuln"
	winnersDefaultGenVuln     = "gen:12095:vuln"
	winnersDefaultRepoID      = "repository:r_12095"
	winnersDefaultServiceID   = "service:payments_12095"
	winnersDefaultCVE         = "CVE-2026-12095"
	winnersDefaultPackageID   = "pkg:npm/example-12095@1.0.0"
)

// TestSupplyChainImpactWinnersDefaultEnvLive proves #12095 end-to-end against a
// disposable PostgreSQL 18 database in the PR-triggered disposable_query lane:
// with migration 358 armed (zero reducer_supply_chain_impact_finding rows in
// fact_records on a post-PR-C2 generation) and the maintained supports/winners
// read models populated by the real production writer, backfill, and resweep,
// an unset ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ ("") resolves to true and
// serves count, five-dimension inventory, grouped inventory, findings, and
// repository-anchored advisory evidence from the maintained read models, while
// an explicit "false" routes to legacy fact_records (returning zero on the new
// generation and refusing grouped inventory).
func TestSupplyChainImpactWinnersDefaultEnvLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if strings.TrimSpace(dsn) == "" {
		dsn = os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN")
		optIn = os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE")
	}
	ctx, db := postgresproof.OpenDisposableDatabase(t, dsn, optIn, 4*time.Minute)
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}

	seedWinnersDefaultPostC2Fixture(t, ctx, db)

	defaultGate := impact.WinnersReadEnabled("")
	if !defaultGate {
		t.Fatal(`impact.WinnersReadEnabled("") = false, want true`)
	}
	if !SupplyChainImpactWinnersReadEnabled("") {
		t.Fatal(`SupplyChainImpactWinnersReadEnabled("") = false, want true`)
	}
	legacyGate := impact.WinnersReadEnabled("false")
	if legacyGate {
		t.Fatal(`impact.WinnersReadEnabled("false") = true, want false`)
	}

	fixedNow := time.Now().UTC()
	readStore := storagepostgres.NewSQLReadStore(db)

	agg := impact.NewPostgresAggregateStoreWithReadModel(db, defaultGate)
	agg.Now = func() time.Time { return fixedNow }
	count, err := agg.CountSupplyChainImpactFindings(ctx, impact.AggregateFilter{Status: "affected_exact"})
	if err != nil {
		t.Fatalf("default-env CountSupplyChainImpactFindings: %v", err)
	}
	if count.TotalFindings != 1 {
		t.Fatalf("default-env count.TotalFindings = %d, want 1", count.TotalFindings)
	}
	if count.Freshness.State != "fresh" || count.Freshness.LatestObservedAt == "" {
		t.Fatalf("default-env count.Freshness = %+v, want fresh with watermark", count.Freshness)
	}

	inv, err := agg.SupplyChainImpactInventory(ctx, impact.AggregateFilter{Status: "affected_exact"}, impact.InventoryByStatus, 10, 0)
	if err != nil {
		t.Fatalf("default-env SupplyChainImpactInventory: %v", err)
	}
	if len(inv.Rows) != 1 || inv.Rows[0].Count != 1 {
		t.Fatalf("default-env SupplyChainImpactInventory = %+v, want 1 row with count 1", inv.Rows)
	}

	grouped := impact.NewPostgresGroupedInventoryStoreWithReadStore(readStore, defaultGate, nil)
	groupedPage, err := grouped.SupplyChainImpactGroupedInventory(ctx, impact.AggregateFilter{Status: "affected_exact"}, impact.GroupedInventoryByService, 10, 0)
	if err != nil {
		t.Fatalf("default-env SupplyChainImpactGroupedInventory: %v", err)
	}
	if groupedPage.DistinctFindings != 1 || len(groupedPage.Rows) != 1 || groupedPage.Rows[0].Value != winnersDefaultServiceID || groupedPage.Rows[0].Count != 1 {
		t.Fatalf("default-env grouped inventory = %+v, want distinct=1 and bucket %q count=1", groupedPage, winnersDefaultServiceID)
	}

	findingsStore := impact.NewPostgresFindingStoreWithReadModel(db, defaultGate)
	findings, err := findingsStore.ListSupplyChainImpactFindings(ctx, impact.FindingFilter{Status: "affected_exact", Limit: 10})
	if err != nil {
		t.Fatalf("default-env ListSupplyChainImpactFindings: %v", err)
	}
	if len(findings) != 1 || findings[0].CVEID != winnersDefaultCVE || findings[0].RepositoryID != winnersDefaultRepoID {
		t.Fatalf("default-env findings = %+v, want 1 finding for %s on %s", findings, winnersDefaultCVE, winnersDefaultRepoID)
	}

	evidenceStore := advisory.NewPostgresEvidenceStoreWithReadModel(readStore, defaultGate)
	evidence, err := evidenceStore.ListAdvisoryEvidence(ctx, advisory.EvidenceFilter{RepositoryID: winnersDefaultRepoID, Limit: 10})
	if err != nil {
		t.Fatalf("default-env ListAdvisoryEvidence: %v", err)
	}
	if len(evidence) != 1 || evidence[0].Key != winnersDefaultCVE {
		t.Fatalf("default-env advisory evidence = %+v, want 1 row for %s", evidence, winnersDefaultCVE)
	}

	// Explicit false routes to the unmaintained legacy fact_records path, which
	// serves zero findings on a post-PR-C2 generation and refuses grouped inventory.
	legacyAgg := impact.NewPostgresAggregateStoreWithReadModel(db, legacyGate)
	legacyCount, err := legacyAgg.CountSupplyChainImpactFindings(ctx, impact.AggregateFilter{Status: "affected_exact"})
	if err != nil {
		t.Fatalf("legacy-env CountSupplyChainImpactFindings: %v", err)
	}
	if legacyCount.TotalFindings != 0 {
		t.Fatalf("legacy-env count.TotalFindings = %d, want 0 on post-PR-C2 generation", legacyCount.TotalFindings)
	}

	legacyFindingsStore := impact.NewPostgresFindingStoreWithReadModel(db, legacyGate)
	legacyFindings, err := legacyFindingsStore.ListSupplyChainImpactFindings(ctx, impact.FindingFilter{Status: "affected_exact", Limit: 10})
	if err != nil {
		t.Fatalf("legacy-env ListSupplyChainImpactFindings: %v", err)
	}
	if len(legacyFindings) != 0 {
		t.Fatalf("legacy-env findings = %d, want 0 on post-PR-C2 generation", len(legacyFindings))
	}

	legacyEvidenceStore := advisory.NewPostgresEvidenceStoreWithReadModel(readStore, legacyGate)
	legacyEvidence, err := legacyEvidenceStore.ListAdvisoryEvidence(ctx, advisory.EvidenceFilter{RepositoryID: winnersDefaultRepoID, Limit: 10})
	if err != nil {
		t.Fatalf("legacy-env ListAdvisoryEvidence: %v", err)
	}
	if len(legacyEvidence) != 0 {
		t.Fatalf("legacy-env advisory evidence = %d, want 0 on post-PR-C2 generation", len(legacyEvidence))
	}

	legacyGrouped := impact.NewPostgresGroupedInventoryStoreWithReadStore(readStore, legacyGate, nil)
	if _, err := legacyGrouped.SupplyChainImpactGroupedInventory(ctx, impact.AggregateFilter{Status: "affected_exact"}, impact.GroupedInventoryByService, 10, 0); !errors.Is(err, impact.ErrGroupedInventoryReadModelUnavailable) {
		t.Fatalf("legacy-env grouped inventory err = %v, want ErrGroupedInventoryReadModelUnavailable", err)
	}

	// #12415: live PostgreSQL proof for GROUPING SETS combined aggregate count parity.
	t.Run("combined_count_grouping_sets_parity_live", func(t *testing.T) {
		runCombinedCountGroupingSetsParityLiveProof(t, ctx, db, fixedNow)
	})
}

func runCombinedCountGroupingSetsParityLiveProof(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	const (
		gsScope  = "scope:12415:grouping_sets"
		gsGen    = "gen:12415:grouping_sets"
		gsCVE    = "CVE-2026-12415"
		blankCVE = "CVE-2026-12416"
		emptyCVE = "CVE-2026-12499"
	)
	seedWinnersDefaultActiveScope(t, ctx, db, gsScope, "vulnerability_intelligence", gsGen, now)

	findings := []supplychaincore.SupplyChainImpactFinding{
		{
			CVEID: gsCVE, AdvisoryID: "GHSA-12415-1", PackageID: "pkg:npm/alpha@1.0.0",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
			Status: supplychaincore.SupplyChainImpactAffectedExact, CVSSScore: 9.8, PriorityScore: 98, PriorityBucket: "critical",
			RepositoryID: "repository:gs_r1",
		},
		{
			CVEID: gsCVE, AdvisoryID: "GHSA-12415-2", PackageID: "pkg:npm/beta@1.0.0",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
			Status: supplychaincore.SupplyChainImpactAffectedDerived, CVSSScore: 7.5, PriorityScore: 75, PriorityBucket: "high",
			RepositoryID: "repository:gs_r1",
		},
		{
			CVEID: gsCVE, AdvisoryID: "GHSA-12415-3", PackageID: "pkg:npm/alpha@1.0.0",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
			Status: supplychaincore.SupplyChainImpactPossiblyAffected, CVSSScore: 0, PriorityScore: 10, PriorityBucket: "",
			RepositoryID: "repository:gs_r2",
		},
		{
			CVEID: gsCVE, AdvisoryID: "GHSA-12415-4", PackageID: "pkg:npm/gamma@1.0.0",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
			Status: supplychaincore.SupplyChainImpactAffectedExact, CVSSScore: 5.0, PriorityScore: 50, PriorityBucket: "medium",
			RepositoryID: "",
		},
		{
			CVEID: gsCVE, AdvisoryID: "GHSA-12415-5", PackageID: "",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_known_fixed",
			Status: supplychaincore.SupplyChainImpactNotAffectedKnownFixed, CVSSScore: 3.1, PriorityScore: 31, PriorityBucket: "low",
			RepositoryID: "repository:gs_r3",
		},
		{
			CVEID: blankCVE, AdvisoryID: "GHSA-12416-1", PackageID: "",
			Ecosystem: "npm", ObservedVersion: "1.0.0", MatchReason: "npm_semver_affected_range",
			Status: supplychaincore.SupplyChainImpactAffectedExact, CVSSScore: 8.0, PriorityScore: 80, PriorityBucket: "high",
			RepositoryID: "",
		},
	}

	// Seed into fact_records inside SeedFindingFacts, then run the production
	// supports backfill + RebuildAllWinners so fact_records, supports, and
	// canonical winners all hold the exact same corpus and supports readiness
	// stays clean for scoped AggregateSupportsCombinedCountQuery parity.
	postgresproof.SeedFindingFacts(t, db, func() {
		for i, f := range findings {
			seedWinnersDefaultFact(t, ctx, db, "fact:12415:gs:"+string(rune('a'+i)), gsScope, gsGen, "reducer_supply_chain_impact_finding", now, map[string]any{
				"finding_id":        "finding:12415:gs:" + string(rune('a'+i)),
				"cve_id":            f.CVEID,
				"advisory_id":       f.AdvisoryID,
				"package_id":        f.PackageID,
				"ecosystem":         f.Ecosystem,
				"observed_version":  f.ObservedVersion,
				"match_reason":      f.MatchReason,
				"impact_status":     string(f.Status),
				"cvss_score":        f.CVSSScore,
				"priority_score":    f.PriorityScore,
				"priority_bucket":   f.PriorityBucket,
				"repository_id":     f.RepositoryID,
				"suppression_state": "active",
			})
		}
	})
	backfill := storagepostgres.SupplyChainImpactSupportsBackfill{
		DB:        storagepostgres.SQLDB{DB: db},
		ChunkSize: 100,
	}
	completed := false
	for step := 0; step < 20; step++ {
		report, err := backfill.RunStep(ctx)
		if err != nil {
			t.Fatalf("supports backfill (grouping_sets) step %d: %v", step, err)
		}
		if report.Complete {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatal("supports backfill (grouping_sets) did not reach completion")
	}
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: db}).RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners(grouping_sets): %v", err)
	}

	winnersAgg := impact.NewPostgresAggregateStoreWithReadModel(db, true)
	winnersAgg.Now = func() time.Time { return now }
	legacyAgg := impact.NewPostgresAggregateStoreWithReadModel(db, false)
	legacyAgg.Now = func() time.Time { return now }

	cases := []struct {
		name      string
		filter    impact.AggregateFilter
		wantTotal int
		wantRepos int
		wantPkgs  int
	}{
		{
			name:      "zero_rows",
			filter:    impact.AggregateFilter{CVEID: emptyCVE},
			wantTotal: 0,
			wantRepos: 0,
			wantPkgs:  0,
		},
		{
			name:      "blank_repo_and_pkg_excluded_from_distinct_counts",
			filter:    impact.AggregateFilter{CVEID: blankCVE},
			wantTotal: 1,
			wantRepos: 0,
			wantPkgs:  0,
		},
		{
			name:      "populated_mixed_blank_and_duplicate_repos_and_pkgs",
			filter:    impact.AggregateFilter{CVEID: gsCVE},
			wantTotal: 5,
			wantRepos: 3, // gs_r1, gs_r2, gs_r3 (blank excluded)
			wantPkgs:  3, // alpha, beta, gamma (blank excluded)
		},
		{
			name:      "scoped_supports_route_parity",
			filter:    impact.AggregateFilter{CVEID: gsCVE, AllowedRepositoryIDs: []string{"repository:gs_r1", "repository:gs_r2"}},
			wantTotal: 3,
			wantRepos: 2, // gs_r1, gs_r2
			wantPkgs:  2, // alpha, beta
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotWinners, err := winnersAgg.CountSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil {
				t.Fatalf("winners CountSupplyChainImpactFindings(%s): %v", tc.name, err)
			}
			// Execute impact.AggregateCombinedCountQuery directly against raw
			// fact_records so scoped cases compare AggregateSupportsCombinedCountQuery
			// against a genuinely different SQL implementation rather than running
			// the supports route on both sides.
			gotRawFacts := runRawFactRecordsCombinedCount(t, ctx, db, tc.filter, now)

			if gotWinners.TotalFindings != tc.wantTotal ||
				gotWinners.AffectedRepositories != tc.wantRepos ||
				gotWinners.AffectedPackages != tc.wantPkgs {
				t.Fatalf("winners(%s) = (total=%d repos=%d pkgs=%d), want (%d, %d, %d)",
					tc.name, gotWinners.TotalFindings, gotWinners.AffectedRepositories, gotWinners.AffectedPackages,
					tc.wantTotal, tc.wantRepos, tc.wantPkgs)
			}
			// Strip Freshness (which legitimately differs between winners watermark and raw fact_records).
			gotWinners.Freshness = impact.AggregateFreshness{}
			wJSON, _ := json.Marshal(gotWinners)
			rJSON, _ := json.Marshal(gotRawFacts)
			if string(wJSON) != string(rJSON) {
				t.Fatalf("winners/supports vs raw fact_records AggregateCombinedCountQuery mismatch (%s):\nwinners:   %s\nraw_facts: %s", tc.name, wJSON, rJSON)
			}
			if len(tc.filter.AllowedRepositoryIDs) == 0 {
				gotLegacy, err := legacyAgg.CountSupplyChainImpactFindings(ctx, tc.filter)
				if err != nil {
					t.Fatalf("legacy CountSupplyChainImpactFindings(%s): %v", tc.name, err)
				}
				gotLegacy.Freshness = impact.AggregateFreshness{}
				lJSON, _ := json.Marshal(gotLegacy)
				if string(wJSON) != string(lJSON) {
					t.Fatalf("winners vs legacy combined count mismatch (%s):\nwinners: %s\nlegacy:  %s", tc.name, wJSON, lJSON)
				}
			}
		})
	}
}

func runRawFactRecordsCombinedCount(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	filter impact.AggregateFilter,
	readAt time.Time,
) impact.AggregateCount {
	t.Helper()
	args := []any{
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		filter.ImageRef,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		readAt,
		// Shared (unscoped) caller-authorization binds ($21..$26); repository
		// scoping is supplied through filter.AllowedRepositoryIDs ($18).
		false, "", "", "", "", array.Of([]string{}),
		filter.KEV,
		filter.Reachability,
	}
	var total, affected, affectedExact, affectedDerived, possiblyAffected, notAffected sql.NullInt64
	var affectedRepositories, affectedPackages sql.NullInt64
	var priorityBuckets, severityBuckets []byte
	if err := db.QueryRowContext(ctx, impact.AggregateCombinedCountQuery, args...).Scan(
		&total, &affected, &affectedExact, &affectedDerived, &possiblyAffected, &notAffected,
		&priorityBuckets, &severityBuckets,
		&affectedRepositories, &affectedPackages,
	); err != nil {
		t.Fatalf("direct impact.AggregateCombinedCountQuery: %v", err)
	}
	decodeBuckets := func(raw []byte) map[string]int {
		out := map[string]int{}
		if len(raw) == 0 || string(raw) == "null" {
			return out
		}
		var rows []struct {
			Bucket string `json:"bucket"`
			Count  int    `json:"bucket_count"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatalf("decode raw combined count buckets %q: %v", string(raw), err)
		}
		for _, r := range rows {
			out[r.Bucket] = r.Count
		}
		return out
	}
	return impact.AggregateCount{
		TotalFindings:        int(total.Int64),
		AffectedFindings:     int(affected.Int64),
		AffectedExact:        int(affectedExact.Int64),
		AffectedDerived:      int(affectedDerived.Int64),
		PossiblyAffected:     int(possiblyAffected.Int64),
		NotAffected:          int(notAffected.Int64),
		AffectedRepositories: int(affectedRepositories.Int64),
		AffectedPackages:     int(affectedPackages.Int64),
		ByPriorityBucket:     decodeBuckets(priorityBuckets),
		BySeverity:           decodeBuckets(severityBuckets),
	}
}

func seedWinnersDefaultPostC2Fixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC()

	for _, scope := range []struct {
		scopeID, scopeKind, generationID string
	}{
		{winnersDefaultScopeImpact, "vulnerability_intelligence", winnersDefaultGenImpact},
		{winnersDefaultScopeRepo, "git_repository", winnersDefaultGenRepo},
		{winnersDefaultScopeVuln, "vulnerability_feed", winnersDefaultGenVuln},
	} {
		seedWinnersDefaultActiveScope(t, ctx, db, scope.scopeID, scope.scopeKind, scope.generationID, now)
	}

	seedWinnersDefaultFact(t, ctx, db, "fact:12095:svc", winnersDefaultScopeRepo, winnersDefaultGenRepo, "reducer_service_catalog_correlation", now, map[string]any{
		"repository_id": winnersDefaultRepoID,
		"service_id":    winnersDefaultServiceID,
		"outcome":       "exact",
	})
	seedWinnersDefaultFact(t, ctx, db, "fact:12095:cve", winnersDefaultScopeVuln, winnersDefaultGenVuln, "vulnerability.cve", now, map[string]any{
		"cve_id":      winnersDefaultCVE,
		"source":      "osv",
		"advisory_id": "GHSA-12095",
		"summary":     "seeded post-PR-C2 default-env proof advisory",
	})

	// Write the finding through the real post-PR-C2 writer: it persists to
	// supply_chain_impact_finding_supports only and leaves fact_records empty of
	// reducer_supply_chain_impact_finding rows while migration 358 stays armed.
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  storagepostgres.SupplyChainImpactBeginner{Beginner: storagepostgres.SQLDB{DB: db}},
		Now: func() time.Time { return now },
	}
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
		FencingToken: 1,
		IntentID:     "intent:12095:default-env",
		ScopeID:      winnersDefaultScopeImpact,
		GenerationID: winnersDefaultGenImpact,
		SourceSystem: "vulnerability_intelligence",
		Cause:        "#12095 default-env live proof",
		Findings: []supplychaincore.SupplyChainImpactFinding{{
			CVEID:           winnersDefaultCVE,
			AdvisoryID:      "GHSA-12095",
			PackageID:       winnersDefaultPackageID,
			Ecosystem:       "npm",
			ObservedVersion: "1.0.0",
			MatchReason:     "npm_semver_affected_range",
			Status:          supplychaincore.SupplyChainImpactAffectedExact,
			CVSSScore:       8.5,
			PriorityScore:   85,
			PriorityBucket:  "high",
			RepositoryID:    winnersDefaultRepoID,
		}},
	}); err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings: %v", err)
	}

	assertWinnersDefaultWriteStopArmed(t, ctx, db, now)

	// Complete the supports backfill marker through the production backfill
	// stepper and rebuild canonical winners from supports.
	backfill := storagepostgres.SupplyChainImpactSupportsBackfill{
		DB:        storagepostgres.SQLDB{DB: db},
		ChunkSize: 100,
	}
	completed := false
	for step := 0; step < 20; step++ {
		report, err := backfill.RunStep(ctx)
		if err != nil {
			t.Fatalf("supports backfill step %d: %v", step, err)
		}
		if report.Complete {
			completed = true
			break
		}
	}
	if !completed {
		t.Fatal("supports backfill did not reach completion")
	}
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: db}).RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	var factCount, supportCount, winnerCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE fact_kind = 'reducer_supply_chain_impact_finding'`).Scan(&factCount); err != nil {
		t.Fatalf("count legacy impact facts: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports`).Scan(&supportCount); err != nil {
		t.Fatalf("count supports: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners`).Scan(&winnerCount); err != nil {
		t.Fatalf("count winners: %v", err)
	}
	if factCount != 0 || supportCount != 1 || winnerCount != 1 {
		t.Fatalf("seeded counts (legacy_facts=%d, supports=%d, winners=%d), want (0, 1, 1)", factCount, supportCount, winnerCount)
	}
}

func seedWinnersDefaultActiveScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, scopeKind, generationID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, $2, 'synthetic', $1, 'synthetic', $1, $3, $3, 'active', $4, '{}'::jsonb)`,
		scopeID, scopeKind, now, generationID,
	); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		generationID, scopeID, now,
	); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
}

func seedWinnersDefaultFact(t *testing.T, ctx context.Context, db *sql.DB, factID, scopeID, generationID, kind string, now time.Time, payload map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, '1.0.0', 'synthetic', 1, 'observed', 'synthetic', $1, $5, $5, $6::jsonb, fact_domain_family($4))`,
		factID, scopeID, generationID, kind, now, string(body),
	); err != nil {
		t.Fatalf("insert fact %s: %v", factID, err)
	}
}

func assertWinnersDefaultWriteStopArmed(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()
	_, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
) VALUES ('fact:12095:rejected', $1, $2, 'reducer_supply_chain_impact_finding',
          'fact:12095:rejected', '1.0.0', 'synthetic', 1, 'observed',
          'synthetic', 'fact:12095:rejected', $3, $3, '{}'::jsonb, fact_domain_family('reducer_supply_chain_impact_finding'))`,
		winnersDefaultScopeImpact, winnersDefaultGenImpact, now,
	)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55000" || pgErr.ConstraintName != "fact_records_reject_supply_chain_impact_finding" {
		t.Fatalf("write-stop trigger probe err = %v, want SQLSTATE 55000 constraint fact_records_reject_supply_chain_impact_finding", err)
	}
}
