// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5"
)

func TestBuildListFindingsFromWinnersQueryOnlyEOL(t *testing.T) {
	t.Parallel()

	readAt := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)

	plainSQL, plainArgs := BuildListFindingsFromWinnersQuery(FindingFilter{
		WorkloadID: "workload:w1",
		Limit:      200,
	}, readAt)
	if strings.Contains(plainSQL, "eol_risk") || strings.Contains(plainSQL, "eol:%") {
		t.Fatalf("BuildListFindingsFromWinnersQuery emitted EOL predicate when OnlyEOL=false:\n%s", plainSQL)
	}

	grantedColumns := map[string]bool{
		"advisory_id": true, "canonical_key": true, "cve_id": true,
		"detection_profile": true, "ecosystem": true, "finding_id": true,
		"image_ref": true, "impact_status": true, "match_reason": true,
		"observed_version": true, "owner_scope_id": true, "package_id": true,
		"payload": true, "priority_bucket": true, "priority_score": true,
		"repository_id": true, "severity_bucket": true, "source_confidence": true,
		"subject_digest": true, "suppression_expires_at": true,
		"suppression_state": true, "winner_fact_id": true, "winner_scope_id": true,
	}
	colRefRe := regexp.MustCompile(`\b(?:w|f)\.([a-z_]+)\b`)

	for _, tc := range []struct {
		name   string
		filter FindingFilter
	}{
		{
			name:   "workload default finding_id sort with cursor",
			filter: FindingFilter{WorkloadID: "workload:w1", AfterFindingID: "finding:10", Limit: 200, OnlyEOL: true},
		},
		{
			name:   "priority_score_desc with cursor and include_suppressed",
			filter: FindingFilter{WorkloadID: "workload:w1", Sort: "priority_score_desc", AfterFindingID: "finding:10", IncludeSuppressed: true, Limit: 50, OnlyEOL: true},
		},
		{
			name:   "suppression_state with repo filter",
			filter: FindingFilter{RepositoryID: "repository:r1", SuppressionState: "accepted_risk", IncludeSuppressed: true, Limit: 25, OnlyEOL: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sqlText, args := BuildListFindingsFromWinnersQuery(tc.filter, readAt)
			assertEveryBoundArgReferenced(t, sqlText, len(args))
			assertOrderByHasNoCaseWhen(t, sqlText)
			if tc.name == "workload default finding_id sort with cursor" && len(args) != len(plainArgs)+1 {
				t.Fatalf("OnlyEOL cursor args len = %d, want %d (cursor +1, OnlyEOL +0)", len(args), len(plainArgs)+1)
			}
			for _, want := range []string{
				"w.advisory_id LIKE 'eol:%'",
				"w.payload->'provenance'->'eol_risk'->>'status'",
				"w.payload->'eol_risk'->>'status'",
			} {
				if !strings.Contains(sqlText, want) {
					t.Fatalf("BuildListFindingsFromWinnersQuery(OnlyEOL=true) missing %q:\n%s", want, sqlText)
				}
			}
			for _, match := range colRefRe.FindAllStringSubmatch(sqlText, -1) {
				if col := match[1]; col != "effective_suppression_state" && !grantedColumns[col] {
					t.Fatalf("BuildListFindingsFromWinnersQuery(OnlyEOL=true) references ungranted column %q", col)
				}
			}
		})
	}
}

func TestListEOLStaticDerivationsKeep32ArgsAndEveryRoutePredicate(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		base    string
		eol     string
		wantSub []string
	}{
		"legacy": {
			base: ListFindingsQuery,
			eol:  ListEOLFindingsQuery,
			wantSub: []string{
				"COALESCE(fact.payload->>'advisory_id', '') LIKE 'eol:%'",
				"fact.payload->'provenance'->'eol_risk'->>'status'",
				"fact.payload->'eol_risk'->>'status'",
			},
		},
		"supports": {
			base: ListFindingsFromSupportsQuery,
			eol:  ListEOLFindingsFromSupportsQuery,
			wantSub: []string{
				"fact.advisory_id LIKE 'eol:%'",
				"fact.payload->'provenance'->'eol_risk'->>'status'",
				"fact.payload->'eol_risk'->>'status'",
				"SELECT * FROM supply_chain_impact_finding_supports WHERE owner_scope_id = ANY($23::text[])",
			},
		},
		"image": {
			base: ListFindingsFromSupportsImageQuery,
			eol:  ListEOLFindingsFromSupportsImageQuery,
			wantSub: []string{
				"image_supports AS MATERIALIZED",
				"fact.advisory_id LIKE 'eol:%'",
				"fact.payload->'provenance'->'eol_risk'->>'status'",
			},
		},
		"supplement": {
			base: ListFindingsFromWinnersSupplementQuery,
			eol:  ListEOLFindingsFromWinnersSupplementQuery,
			wantSub: []string{
				"w.advisory_id LIKE 'eol:%'",
				"w.payload->'provenance'->'eol_risk'->>'status'",
				"AS has_eol",
				"AND source.has_eol",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(tc.base, "eol:%") || strings.Contains(tc.base, "eol_risk") {
				t.Fatalf("non-EOL base query %s must remain unmodified", name)
			}
			assertEveryBoundArgReferenced(t, tc.eol, 32)
			if strings.Contains(tc.eol, "$33") {
				t.Fatalf("%s EOL query must keep 32-parameter signature without $33", name)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(tc.eol, sub) {
					t.Fatalf("%s EOL query missing %q:\n%s", name, sub, tc.eol)
				}
			}
		})
	}
}

func TestListSupplyChainImpactFindingsOnlyEOLRoutesThroughAllPaths(t *testing.T) {
	t.Parallel()

	if (FindingFilter{OnlyEOL: true}).HasScope() {
		t.Fatal("HasScope() must remain false when OnlyEOL is set without a scope selector")
	}

	for _, tc := range []struct {
		name      string
		winners   bool
		filter    FindingFilter
		wantQuery string
		wantCache bool
	}{
		{
			name:      "legacy non-EOL keeps ListFindingsQuery",
			winners:   false,
			filter:    FindingFilter{WorkloadID: "wl:1", Limit: 10},
			wantQuery: ListFindingsQuery,
		},
		{
			name:      "legacy OnlyEOL uses ListEOLFindingsQuery",
			winners:   false,
			filter:    FindingFilter{WorkloadID: "wl:1", Limit: 10, OnlyEOL: true},
			wantQuery: ListEOLFindingsQuery,
		},
		{
			name:      "supports grant OnlyEOL uses ListEOLFindingsFromSupportsQuery",
			winners:   true,
			filter:    FindingFilter{WorkloadID: "wl:1", AllowedScopeIDs: []string{"scope:a"}, Limit: 10, OnlyEOL: true},
			wantQuery: ListEOLFindingsFromSupportsQuery,
		},
		{
			name:      "supports image OnlyEOL uses ListEOLFindingsFromSupportsImageQuery",
			winners:   true,
			filter:    FindingFilter{ImageRef: "ghcr.io/a:1", Limit: 10, OnlyEOL: true},
			wantQuery: ListEOLFindingsFromSupportsImageQuery,
		},
		{
			name:      "winners supplement OnlyEOL uses ListEOLFindingsFromWinnersSupplementQuery",
			winners:   true,
			filter:    FindingFilter{WorkloadID: "wl:1", DetectionProfile: ProfilePrecise, Limit: 10, OnlyEOL: true},
			wantQuery: ListEOLFindingsFromWinnersSupplementQuery,
		},
		{
			name:      "winners route OnlyEOL uses dynamic winners query",
			winners:   true,
			filter:    FindingFilter{WorkloadID: "wl:1", Limit: 10, OnlyEOL: true},
			wantCache: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var recordedQuery string
			var recordedArgs []any
			probe := routeQueryer()
			innerOnRows := probe.onRows
			probe.onRows = func(query string) (db.Rows, error) {
				if !strings.Contains(query, "supply_chain_impact_finding_supports_backfill") &&
					query != SelectWinnersWatermarkQuery &&
					!strings.Contains(query, "set_config('jit'") {
					recordedQuery = query
				}
				return innerOnRows(query)
			}
			if tc.wantCache {
				rec := &recordingWinnersQueryer{}
				store := NewPostgresFindingStoreWithReadStore(rec, tc.winners)
				_, _ = store.ListSupplyChainImpactFindings(context.Background(), tc.filter)
				recordedQuery = rec.lastQuery
				recordedArgs = rec.lastArgs
				if len(recordedArgs) < 2 || recordedArgs[0] != pgx.QueryExecModeCacheDescribe {
					t.Fatalf("winners OnlyEOL args = %#v, want pgx.QueryExecModeCacheDescribe prefix", recordedArgs)
				}
				if !strings.Contains(recordedQuery, "w.advisory_id LIKE 'eol:%'") {
					t.Fatalf("winners OnlyEOL SQL missing EOL predicate:\n%s", recordedQuery)
				}
				return
			}
			store := NewPostgresFindingStoreWithReadStore(probe, tc.winners)
			if _, err := store.ListSupplyChainImpactFindings(context.Background(), tc.filter); err != nil {
				t.Fatalf("ListSupplyChainImpactFindings() err = %v", err)
			}
			if recordedQuery != tc.wantQuery {
				t.Fatalf("selected wrong SQL query for %s", tc.name)
			}
		})
	}
}

func verifyOnlyEOLParityAndLargeWorkload(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()

	const (
		eolScope      = "git-repository-scope:repository:eol_only_live"
		eolGen        = "gen:eol_only_live"
		eolOldGen     = "gen:eol_only_live:old"
		otherScope    = "git-repository-scope:repository:eol_other_wl"
		otherGen      = "gen:eol_other_wl"
		eolWorkload   = "workload:eol_only_live"
		otherWorkload = "workload:eol_other_wl"
		sharedImage   = "ghcr.io/example/eol-app:8"
	)
	groupedLiveScope(t, ctx, database, eolScope, eolGen)
	groupedLiveScope(t, ctx, database, otherScope, otherGen)
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at, payload)
VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`, eolOldGen, eolScope); err != nil {
		t.Fatalf("insert superseded generation: %v", err)
	}

	groupedLiveFact(t, ctx, database, "runtime:eol_only_live", eolScope, eolGen, "reducer_workload_identity", map[string]any{
		"repository_id": "repository:eol_only_live",
		"workload_id":   eolWorkload,
	})
	groupedLiveFact(t, ctx, database, "runtime:eol_other_wl", otherScope, otherGen, "reducer_workload_identity", map[string]any{
		"repository_id": "repository:eol_other_wl",
		"workload_id":   otherWorkload,
	})

	// Bulk-seed 2,050 non-EOL CVEs sorting lexically before "finding:zzzz_*" so an
	// unfiltered 200x10=2,000 page scan would drop the EOL findings silently.
	groupedLiveNonEOLFindingPadBulk(t, ctx, database, eolScope, eolGen, "repository:eol_only_live", 2050)

	seedEOL := func(factID, scope, gen, findingID, repo, cve, advisory, image, profile, suppression string, score int, extra map[string]any) {
		payload := map[string]any{
			"finding_id":        findingID,
			"cve_id":            cve,
			"advisory_id":       advisory,
			"package_id":        "pkg:maven/" + findingID,
			"impact_status":     "affected_exact",
			"observed_version":  "2.3.30",
			"match_reason":      "maven_range_match",
			"repository_id":     repo,
			"priority_score":    score,
			"priority_bucket":   "high",
			"cvss_score":        7.5,
			"image_ref":         image,
			"detection_profile": profile,
		}
		if suppression != "" {
			payload["suppression_state"] = suppression
		}
		for k, v := range extra {
			payload[k] = v
		}
		groupedLiveFact(t, ctx, database, factID, scope, gen, FindingFactKind, payload)
	}

	eolMeta := map[string]any{
		"status": "eol", "cycle": "8", "product": "java", "vendor": "oracle", "eol_date": "2026-03-31",
	}
	seedEOL("fact:zzzz_eol_cve", eolScope, eolGen, "finding:zzzz_eol_cve", "repository:eol_only_live",
		"CVE-2017-5638", "CVE-2017-5638", sharedImage, ProfilePrecise, "", 92,
		map[string]any{"provenance": map[string]any{"eol_risk": eolMeta}})
	seedEOL("fact:zzzz_eol_prefix", eolScope, eolGen, "finding:zzzz_eol_prefix", "repository:eol_only_live",
		"", "eol:tomcat:8.5", "", ProfileComprehensive, "", 65, nil)
	seedEOL("fact:zzzz_eol_standalone", eolScope, eolGen, "finding:zzzz_eol_standalone", "repository:eol_only_live",
		"", "eol:java:8", sharedImage, ProfilePrecise, "", 88,
		map[string]any{"provenance": map[string]any{"eol_risk": eolMeta}})
	seedEOL("fact:zzzz_eol_top", eolScope, eolGen, "finding:zzzz_eol_top", "repository:eol_only_live",
		"CVE-2020-9999", "CVE-2020-9999", "", ProfileComprehensive, "", 55,
		map[string]any{"eol_risk": map[string]any{"status": "support_ending", "product": "jetty", "cycle": "10"}})
	seedEOL("fact:zzzz_eol_suppressed", eolScope, eolGen, "finding:zzzz_eol_suppressed", "repository:eol_only_live",
		"", "eol:jetty:9", "", ProfileComprehensive, "accepted_risk", 75,
		map[string]any{"provenance": map[string]any{"eol_risk": eolMeta}})
	seedEOL("fact:zzzz_eol_empty", eolScope, eolGen, "finding:zzzz_eol_empty", "repository:eol_only_live",
		"CVE-2026-8888", "CVE-2026-8888", "", ProfilePrecise, "", 50,
		map[string]any{"provenance": map[string]any{"eol_risk": map[string]any{"status": ""}}})
	seedEOL("fact:zzzz_eol_old_gen", eolScope, eolOldGen, "finding:zzzz_eol_old_gen", "repository:eol_only_live",
		"", "eol:struts:2.3", "", ProfileComprehensive, "", 80,
		map[string]any{"provenance": map[string]any{"eol_risk": eolMeta}})
	seedEOL("fact:zzzz_eol_other_wl", otherScope, otherGen, "finding:zzzz_eol_other_wl", "repository:eol_other_wl",
		"", "eol:java:11", "", ProfileComprehensive, "", 70,
		map[string]any{"provenance": map[string]any{"eol_risk": eolMeta}})

	if _, err := database.ExecContext(ctx, `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = NULL, cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = ''`); err != nil {
		t.Fatalf("reset backfill marker: %v", err)
	}
	runSupportsBackfillWithChunk(t, ctx, database, 1000)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	legacy := PostgresFindingStore{DB: database, ReadFromWinners: false}
	winners := PostgresFindingStore{DB: database, ReadFromWinners: true}

	rowIDs := func(rows []FindingRow) []string {
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.FindingID)
		}
		return ids
	}

	cases := []struct {
		name    string
		filter  FindingFilter
		wantIDs []string
	}{
		{
			name:    "workload OnlyEOL past 2050 non-EOL CVEs",
			filter:  FindingFilter{WorkloadID: eolWorkload, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_prefix", "finding:zzzz_eol_standalone", "finding:zzzz_eol_top"},
		},
		{
			name:    "workload OnlyEOL keyset page 1",
			filter:  FindingFilter{WorkloadID: eolWorkload, Limit: 2, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_prefix"},
		},
		{
			name:    "workload OnlyEOL keyset page 2",
			filter:  FindingFilter{WorkloadID: eolWorkload, AfterFindingID: "finding:zzzz_eol_prefix", Limit: 2, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_standalone", "finding:zzzz_eol_top"},
		},
		{
			name:    "workload OnlyEOL priority_score_desc with cursor",
			filter:  FindingFilter{WorkloadID: eolWorkload, Sort: "priority_score_desc", AfterFindingID: "finding:zzzz_eol_cve", Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_standalone", "finding:zzzz_eol_prefix", "finding:zzzz_eol_top"},
		},
		{
			name:    "workload OnlyEOL include_suppressed",
			filter:  FindingFilter{WorkloadID: eolWorkload, IncludeSuppressed: true, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_prefix", "finding:zzzz_eol_standalone", "finding:zzzz_eol_suppressed", "finding:zzzz_eol_top"},
		},
		{
			name:    "supports grant scoped to eol_only_live",
			filter:  FindingFilter{Status: "affected_exact", AllowedScopeIDs: []string{eolScope}, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_prefix", "finding:zzzz_eol_standalone", "finding:zzzz_eol_top"},
		},
		{
			name:    "supports grant scoped to eol_other_wl",
			filter:  FindingFilter{Status: "affected_exact", AllowedScopeIDs: []string{otherScope}, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_other_wl"},
		},
		{
			name:    "supports image_ref OnlyEOL",
			filter:  FindingFilter{ImageRef: sharedImage, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_standalone"},
		},
		{
			name:    "winners supplement profile=precise OnlyEOL",
			filter:  FindingFilter{WorkloadID: eolWorkload, DetectionProfile: ProfilePrecise, Limit: 10, OnlyEOL: true},
			wantIDs: []string{"finding:zzzz_eol_cve", "finding:zzzz_eol_standalone"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := legacy.ListSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil {
				t.Fatalf("legacy OnlyEOL query error = %v", err)
			}
			got, err := winners.ListSupplyChainImpactFindings(ctx, tc.filter)
			if err != nil {
				t.Fatalf("winners OnlyEOL query error = %v", err)
			}
			if !slices.Equal(rowIDs(want), tc.wantIDs) {
				t.Fatalf("legacy IDs = %v, want %v", rowIDs(want), tc.wantIDs)
			}
			if !slices.Equal(rowIDs(got), tc.wantIDs) {
				t.Fatalf("winners IDs = %v, want %v", rowIDs(got), tc.wantIDs)
			}
			wantJSON, _ := json.Marshal(want)
			gotJSON, _ := json.Marshal(got)
			if string(wantJSON) != string(gotJSON) {
				t.Fatalf("winners OnlyEOL payload differs from legacy\nlegacy:  %s\nwinners: %s", wantJSON, gotJSON)
			}
			if len(got) > 0 && got[0].FindingID == "finding:zzzz_eol_cve" && (got[0].EOLRisk == nil || got[0].EOLRisk.Status != "eol") {
				t.Fatalf("decoded EOLRisk = %+v, want eol", got[0].EOLRisk)
			}
		})
	}
}
