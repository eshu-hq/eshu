// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// TestStampedSummaryQueryProvesLivenessFromOwnerStamps pins #12438 shape A'
// at the SQL level: the stamped summary builders must not join fact_records
// for owner liveness (the 565 GB join that timed count_cloud_resources out),
// must re-check the stamped (scope_id, generation_id) against
// ingestion_scopes/scope_generations with the same repository/scope grant
// the legacy active_generations CTE enforced, and must predicate on the
// stamped tombstone and AppSync verdicts. Kind-filtered identity/tfstate
// fact reads for management_origin stay, so fact_records may appear only in
// those branches.
func TestStampedSummaryQueryProvesLivenessFromOwnerStamps(t *testing.T) {
	t.Parallel()

	scoped := CloudResourceSummaryFilter{
		GroupBy: "resource_type", Limit: 10,
		AllowedRepositoryIDs: []string{"repository:infra"},
		AllowedScopeIDs:      []string{"aws:cloud:123456789012:us-east-1:s3"},
	}
	sql, _ := buildCloudResourceSummaryStampedQueryWithMatches(scoped, cloudResourceFactMatches{})
	for _, want := range []string{
		"JOIN ingestion_scopes AS live_scope",
		"live_scope.scope_id = owner.winning_row->>'scope_id'",
		"live_scope.active_generation_id = owner.winning_row->>'generation_id'",
		"JOIN scope_generations AS live_generation",
		"live_generation.status = 'active'",
		"live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY(",
		"live_scope.scope_id = ANY(",
		"owner.winning_row->>'source_is_tombstone' = 'false'",
		"owner.winning_row->>'source_payload_appsync_key' = 'false'",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("stamped summary SQL missing %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "fact_records") {
		t.Fatalf("stamped summary SQL without management_origin still reads fact_records:\n%s", sql)
	}
	if strings.Contains(sql, "active_generations") {
		t.Fatalf("stamped summary SQL without management_origin still builds active_generations:\n%s", sql)
	}

	// management_origin keeps the kind-filtered identity/tfstate reads (and
	// therefore the active_generations CTE they ride), but owner liveness
	// still comes from the stamps, never the source-fact join.
	origin := scoped
	origin.GroupBy = "management_origin"
	originSQL, _ := buildCloudResourceSummaryStampedQueryWithMatches(origin, cloudResourceFactMatches{})
	if !strings.Contains(originSQL, "reducer_cloud_resource_identity") ||
		!strings.Contains(originSQL, "terraform_state_resource") {
		t.Fatalf("stamped origin summary SQL lost kind-filtered origin reads:\n%s", originSQL)
	}
	if strings.Contains(originSQL, "fact.fact_id = owner.winning_row->>'source_fact_id'") ||
		strings.Contains(originSQL, "fact_records AS fact") {
		t.Fatalf("stamped origin summary SQL still joins the source fact for liveness:\n%s", originSQL)
	}
	if !strings.Contains(originSQL, "live_scope.scope_id = owner.winning_row->>'scope_id'") {
		t.Fatalf("stamped origin summary SQL missing stamped liveness join:\n%s", originSQL)
	}
}

// TestStampedOwningRepoBatchQueryProvesLivenessFromOwnerStamps applies the
// same pin to the owning-repo candidate batch builder, including the scoped
// grant inside its liveness lateral.
func TestStampedOwningRepoBatchQueryProvesLivenessFromOwnerStamps(t *testing.T) {
	t.Parallel()

	sql, _ := buildCloudResourceOwningRepoSummaryStampedBatchQuery(CloudResourceSummaryFilter{
		GroupBy: "resource_type", OwningRepoID: "repository:infra",
		AllowedRepositoryIDs: []string{"repository:infra"},
		AllowedScopeIDs:      []string{"aws:cloud:123456789012:us-east-1:s3"},
	}, cloudResourceFactMatches{}, "", "", 500)
	if strings.Contains(sql, "fact_records") {
		t.Fatalf("stamped owning-repo batch SQL still reads fact_records:\n%s", sql)
	}
	for _, want := range []string{
		"scope.scope_id = owner.winning_row->>'scope_id'",
		"scope.active_generation_id = owner.winning_row->>'generation_id'",
		"generation.generation_id = scope.active_generation_id",
		"generation.status = 'active'",
		"scope.scope_kind = 'repository' AND scope.source_key = ANY(",
		"scope.scope_id = ANY(",
		"owner.winning_row->>'source_is_tombstone' = 'false'",
		"owner.winning_row->>'source_payload_appsync_key' = 'false'",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("stamped owning-repo batch SQL missing %q:\n%s", want, sql)
		}
	}
}

// TestLegacySummaryBuildersRemainAsDifferentialOracle pins that the legacy
// fact-join builders stay shipped as the differential test's old-query source
// while production requests always use stamped owner liveness (#12438, #12922).
func TestLegacySummaryBuildersRemainAsDifferentialOracle(t *testing.T) {
	t.Parallel()

	legacy, _ := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy: "resource_type", Limit: 10, AllScopes: true,
	}, cloudResourceFactMatches{})
	if !strings.Contains(legacy, "JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'") {
		t.Fatalf("legacy summary builder lost its fact join (differential source drift):\n%s", legacy)
	}
}

// TestFullyStampedSummaryReadsNoFactRecords pins #12444: with both markers
// the summary (every group_by x management_origin combination) and the
// origin list builders must read cloud_resource_origin_inputs instead of
// fact_records, with the precomputed config_repo_id grant arm.
func TestFullyStampedSummaryReadsNoFactRecords(t *testing.T) {
	t.Parallel()

	for _, groupBy := range []string{"resource_type", "provider", "account_id", "region", "management_origin"} {
		for _, origin := range []string{"", "applied", "declared", "observed", "unknown", "arbitrary"} {
			for _, allScopes := range []bool{true, false} {
				filter := CloudResourceSummaryFilter{
					GroupBy: groupBy, ManagementOrigin: origin, Limit: 10, AllScopes: allScopes,
				}
				if !allScopes {
					filter.AllowedRepositoryIDs = []string{"repository:infra"}
					filter.AllowedScopeIDs = []string{"aws:cloud:123456789012:us-east-1:s3"}
				}
				sql, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
				if strings.Contains(sql, "fact_records") {
					t.Fatalf("fully stamped summary group_by=%s origin=%q all=%v reads fact_records:\n%s", groupBy, origin, allScopes, sql)
				}
				if origin != "" || groupBy == "management_origin" {
					if !strings.Contains(sql, "cloud_resource_origin_inputs") {
						t.Fatalf("fully stamped summary group_by=%s origin=%q missing origin inputs:\n%s", groupBy, origin, sql)
					}
					if !allScopes && !strings.Contains(sql, "config_repo_id = ANY(") && origin != "declared" {
						// declared candidates carry no tfstate arm; every
						// other scoped origin branch must keep the tfstate
						// config-repo grant arm on the precomputed column.
						if origin == "" || origin == "applied" || groupBy == "management_origin" {
							t.Fatalf("scoped fully stamped summary origin=%q lost config_repo_id grant arm:\n%s", origin, sql)
						}
					}
				}
			}
		}
	}
	for _, origin := range []string{"applied", "declared", "observed", "unknown"} {
		listSQL, _ := buildCloudResourceOriginListQuery(CloudResourceListPageFilter{
			ManagementOrigin: origin, Limit: 10,
			AllowedRepositoryIDs: []string{"repository:infra"},
			AllowedScopeIDs:      []string{"aws:cloud:123456789012:us-east-1:s3"},
		}, cloudResourceFactMatches{}, true, true)
		if strings.Contains(listSQL, "fact_records") {
			t.Fatalf("fully stamped list origin=%s reads fact_records:\n%s", origin, listSQL)
		}
		if !strings.Contains(listSQL, "cloud_resource_origin_inputs") {
			t.Fatalf("fully stamped list origin=%s missing origin inputs:\n%s", origin, listSQL)
		}
	}
}

// TestStampedOriginGroupSummaryReadsOwnersOnce pins the #12517 shape of the
// fully stamped origin group path. At 44,000 owners the shipped shape read
// graph_node_owner twice (origin picks, then a stamped-liveness pass joined
// back on uid, which spilled), evaluated the raw-identity CASE once per pick
// join, and probed ingestion_scopes once per live owner. The owner heap is
// now read once, the raw identity is computed once behind an OFFSET 0 fence,
// a second fence keeps the remaining predicates above the pick joins so they
// cannot collapse the owner estimate into per-owner CTE rescans, a third
// fence makes the group keys plain columns so the planner does not estimate
// one group per owner, and liveness is checked per distinct
// (scope_id, generation_id) stamp over the tallied owners.
func TestStampedOriginGroupSummaryReadsOwnersOnce(t *testing.T) {
	t.Parallel()

	keyedTally := regexp.MustCompile(`owner_tally AS MATERIALIZED \(\s*SELECT keyed\.group_key, keyed\.scope_id, keyed\.generation_id, COUNT\(\*\)::bigint AS owner_count\s+FROM \(`)
	keyedFence := regexp.MustCompile(`OFFSET 0\s*\) AS keyed\s+GROUP BY 1, 2, 3`)

	for name, filter := range map[string]CloudResourceSummaryFilter{
		"group_by_origin":  {GroupBy: "management_origin", Limit: 10, AllScopes: true},
		"observed_by_type": {GroupBy: "resource_type", ManagementOrigin: "observed", Limit: 10, AllScopes: true},
		"scoped_filtered": {
			GroupBy: "management_origin", Region: "us-east-1", Limit: 10,
			AllowedRepositoryIDs: []string{"repository:infra"},
			AllowedScopeIDs:      []string{"aws:cloud:123456789012:us-east-1:s3"},
		},
	} {
		sql, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
		for fragment, want := range map[string]int{
			"FROM graph_node_owner":                               1,
			migrations.CloudResourceOwnerRawIdentitySQL("owner."): 1,
			"OFFSET 0":         3,
			"GROUP BY 1, 2, 3": 1,
		} {
			if got := strings.Count(sql, fragment); got != want {
				t.Fatalf("%s: %q appears %d times, want %d:\n%s", name, fragment, got, want, sql)
			}
		}
		if !keyedTally.MatchString(sql) || !keyedFence.MatchString(sql) {
			t.Fatalf("%s: tally does not group the three keyed columns behind a fence:\n%s", name, sql)
		}
		if strings.Contains(sql, "live_scope.scope_id = owner.winning_row->>'scope_id'") {
			t.Fatalf("%s: liveness is still joined once per owner row:\n%s", name, sql)
		}
		for _, want := range []string{
			"live_scope.scope_id = tally.scope_id AND live_scope.active_generation_id = tally.generation_id",
			"live_generation.status = 'active'",
			"SUM(tally.owner_count)::bigint AS group_count",
		} {
			if !strings.Contains(sql, want) {
				t.Fatalf("%s: tallied liveness join missing %q:\n%s", name, want, sql)
			}
		}
		if !filter.AllScopes && !strings.Contains(sql, "live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY(") {
			t.Fatalf("%s: scoped tally lost the live-scope grant:\n%s", name, sql)
		}
	}
}

// TestStampedOriginGroupSummaryFiltersOwnerScan pins where the group path
// applies caller filters (#12517). Applied above the leg joins, a selective
// filter still paid all three joins for every owner. As bare equalities in the
// scan, each takes the 0.005 equality default, the owner estimate collapses and
// the leg joins become disk-spilling merges. The COALESCE wrapper keeps the
// early prune and estimates 0.5, the boolean default. The origin filter needs
// the leg joins, so it stays above them.
func TestStampedOriginGroupSummaryFiltersOwnerScan(t *testing.T) {
	t.Parallel()

	segments := func(filter CloudResourceSummaryFilter) (scan, outer string) {
		t.Helper()
		sql, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
		_, afterFrom, hasScan := strings.Cut(sql, "FROM graph_node_owner AS owner")
		scan, rest, hasInnerFence := strings.Cut(afterFrom, "OFFSET 0")
		_, outer, hasOuterFence := strings.Cut(rest, "OFFSET 0")
		if !hasScan || !hasInnerFence || !hasOuterFence {
			t.Fatalf("owner scan or fences missing:\n%s", sql)
		}
		return strings.TrimSpace(scan), outer
	}

	scan, _ := segments(CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 10, AllScopes: true})
	if !strings.HasSuffix(scan, migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.")) {
		t.Fatalf("unfiltered owner scan carries extra predicates:\n%s", scan)
	}

	scan, outer := segments(CloudResourceSummaryFilter{
		GroupBy: "management_origin", ManagementOrigin: "observed", Limit: 10, AllScopes: true,
		Provider: "aws", ResourceType: "aws_s3_bucket", Region: "us-east-1",
		AccountID: "123456789012", ServiceKind: "storage", State: "available", Query: "logs",
	})
	if !strings.Contains(scan, "AND COALESCE((") || !strings.HasSuffix(scan, "), FALSE)") {
		t.Fatalf("caller filters are not wrapped in COALESCE:\n%s", scan)
	}
	for _, fragment := range []string{
		"owner.winning_row->>'collector_kind' = ANY(",
		"owner.winning_row->>'resource_type' = $",
		"owner.winning_row->>'region' = $",
		"owner.winning_row->>'account_id' = $",
		"owner.winning_row->>'service_kind' = $",
		"owner.winning_row->>'state' = $",
		" LIKE $",
		"strpos(lower(owner.uid), lower($",
	} {
		if !strings.Contains(scan, fragment) || strings.Contains(outer, fragment) {
			t.Fatalf("filter %q is not applied only in the owner scan:\nscan: %s\nouter: %s", fragment, scan, outer)
		}
	}
	for _, fragment := range []string{"owner.uid_origin", "source_is_tombstone"} {
		if strings.Contains(scan, fragment) || !strings.Contains(outer, fragment) {
			t.Fatalf("predicate %q left the post-join filter:\nscan: %s\nouter: %s", fragment, scan, outer)
		}
	}
	// Bare, the origin equality gets the 0.005 default and owner_tally sorts and
	// spills instead of hashing; the wrapped boolean gets 0.5.
	originExpr := cloudResourceEffectiveOriginSQL("owner.uid_origin", "owner.raw_origin", "owner.state_key IS NOT NULL", "'unknown'")
	wrapped := regexp.MustCompile(`AND COALESCE\(\(` + regexp.QuoteMeta(originExpr) + `\) = \$\d+, FALSE\)`)
	if !wrapped.MatchString(outer) {
		t.Fatalf("origin predicate is not wrapped in COALESCE(..., FALSE):\n%s", outer)
	}
}

// buildCloudResourceOriginListQueryWithMatches is the legacy list builder
// wrapper used by tests as the differential oracle for stamped vs fact-backed
// list reads.
func buildCloudResourceOriginListQueryWithMatches(
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) (string, []any) {
	return buildCloudResourceOriginListQuery(filter, matches, false, false)
}

// TestOriginKeySQLDelegatesToMigrations is the byte-equality drift guard:
// the query builders and the #12444 materializer must emit identical key
// normalization SQL from the single migrations source.
func TestOriginKeySQLDelegatesToMigrations(t *testing.T) {
	t.Parallel()

	if cloudResourceTFStateScanKeyExpr("f") != migrations.CloudTFStateScanKeySQL("f") ||
		cloudResourceTFStateIdentityExpr("f") != migrations.CloudTFStateIdentitySQL("f") ||
		cloudResourceTFStateMultiCloudPredicate("f") != migrations.CloudTFStateMultiCloudPredicateSQL("f") ||
		cloudResourceIdentityRawIdentityExpr("f.") != migrations.CloudResourceIdentityRawIdentitySQL("f.") {
		t.Fatal("query key SQL drifted from migrations shared source")
	}
}

// TestStampedListObservedKeepsLivenessLateral pins the #12444 P1 fence:
// the stamped non-managed list must prove liveness through the LIMIT 1
// src_ok lateral (grant inside), never bare scope/generation joins
// that let the planner hash the whole live set before LIMIT.
func TestStampedListObservedKeepsLivenessLateral(t *testing.T) {
	t.Parallel()

	for _, allScopes := range []bool{true, false} {
		filter := CloudResourceListPageFilter{
			ManagementOrigin: "observed", Limit: 51, AllScopes: allScopes,
		}
		if !allScopes {
			filter.AllowedRepositoryIDs = []string{"repository:infra"}
			filter.AllowedScopeIDs = []string{"aws:cloud:123456789012:us-east-1:s3"}
		}
		sql, _ := buildCloudResourceOriginListQuery(filter, cloudResourceFactMatches{}, true, true)
		if !strings.Contains(sql, "JOIN LATERAL (") || !strings.Contains(sql, "AS src_ok ON TRUE") {
			t.Fatalf("allScopes=%v: stamped observed list lost the src_ok lateral:\n%s", allScopes, sql)
		}
		if strings.Contains(sql, "live_scope") {
			t.Fatalf("allScopes=%v: stamped observed list still joins live_scope bare:\n%s", allScopes, sql)
		}
		if !allScopes && !strings.Contains(sql, "scope.scope_id = ANY(") {
			t.Fatalf("scoped stamped observed list lost the in-lateral grant:\n%s", sql)
		}
	}
}

// TestStampedManagedCandidatesCarryLiteralOriginList pins the partial
// managed-index predicate: both identity candidate arms must repeat
// the literal IN list so a generic prepared plan can prove the
// partial index applies for a parameterized origin.
func TestStampedManagedCandidatesCarryLiteralOriginList(t *testing.T) {
	t.Parallel()

	ctes := buildStampedManagedOriginCandidateCTEs("declared", true, "$1", "$2", "$3")
	joined := strings.Join(ctes, "\n")
	if got := strings.Count(joined, "inp.management_origin IN ('applied', 'declared')"); got != 2 {
		t.Fatalf("stamped managed candidate arms carry %d literal origin lists, want 2:\n%s", got, joined)
	}
}

// TestOriginIndexedPredicatesStayRaw pins the #12444 round-2 contract:
// the three shipped expression indexes (470 owner managed origin,
// 118 retract admission uid, 468 identity origin+raw) only match RAW
// jsonb extraction, so their query predicates must never wrap the
// indexed expression in btrim. Trimming lives only in SELECT output
// expressions, and the satellite stores raw values so legacy and
// stamped builders agree on whitespace-padded inputs.
func TestOriginIndexedPredicatesStayRaw(t *testing.T) {
	t.Parallel()

	legacyList, _ := buildCloudResourceOriginListQueryWithMatches(
		CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 51, AllScopes: true},
		cloudResourceFactMatches{})
	stampedList, _ := buildCloudResourceOriginListQuery(
		CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 51, AllScopes: true},
		cloudResourceFactMatches{}, true, true)
	for name, sql := range map[string]string{"legacy": legacyList, "stamped": stampedList} {
		for _, banned := range []string{
			"btrim(f.payload->>'cloud_resource_uid')",
			"btrim(id_fact.payload->>'management_origin')",
			"BTRIM(owner.winning_row->>'management_origin'), '') IN (",
		} {
			if strings.Contains(sql, banned) {
				t.Fatalf("%s list wraps an indexed predicate in btrim (%q):\n%s", name, banned, sql)
			}
		}
	}
	for _, want := range []string{
		"f.payload->>'cloud_resource_uid' = owner.uid",
		"id_fact.payload->>'management_origin' IN ('applied', 'declared')",
		"owner.winning_row->>'management_origin' IN ('applied', 'declared')",
	} {
		if !strings.Contains(legacyList, want) {
			t.Fatalf("legacy list missing raw indexed predicate %q:\n%s", want, legacyList)
		}
	}
	if !strings.Contains(stampedList, "owner.winning_row->>'management_origin' IN ('applied', 'declared')") {
		t.Fatalf("stamped list owner arm is not the raw 470 predicate:\n%s", stampedList)
	}
	// Stamped identity picks trim only in the output expression.
	if !strings.Contains(stampedList, "NULLIF(btrim(inp.management_origin), '') AS management_origin") {
		t.Fatalf("stamped list does not trim origin in output:\n%s", stampedList)
	}
	// Legacy group reduction keys on the raw uid (118 semantics).
	groupSQL, _ := buildCloudResourceSummaryQueryWithMatches(
		CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 50, AllScopes: true},
		cloudResourceFactMatches{})
	if !strings.Contains(groupSQL, "id_fact.payload->>'cloud_resource_uid' AS uid") {
		t.Fatalf("legacy group uid key is not raw:\n%s", groupSQL)
	}
}

// TestStampedOwningRepoBatchKeepsVerdictsInsideLateral pins the
// round-2 cleanup: the stamped tombstone/AppSync verdicts may appear
// exactly once, inside the LIMIT 1 liveness lateral; a duplicate
// outer WHERE on the jsonb expressions crushes the owner estimate
// and loses the page-index ordered scan.
func TestStampedOwningRepoBatchKeepsVerdictsInsideLateral(t *testing.T) {
	t.Parallel()

	sql, _ := buildCloudResourceOwningRepoSummaryStampedBatchQuery(
		CloudResourceSummaryFilter{GroupBy: "resource_type", AllScopes: true},
		cloudResourceFactMatches{}, "", "", 500)
	for _, verdict := range []string{"source_is_tombstone' = 'false'", "source_payload_appsync_key' = 'false'"} {
		if got := strings.Count(sql, verdict); got != 1 {
			t.Fatalf("stamped owning-repo batch repeats verdict %q %d times, want 1 (in-lateral only):\n%s", verdict, got, sql)
		}
	}
}

// buildCloudResourceSummaryQueryWithMatches builds the legacy summary query as
// a differential-test oracle (#12438). Production callers always use the
// stamped builders after #12922 retired the one-shot stamp backfill.
func buildCloudResourceSummaryQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
	return buildCloudResourceSummaryQuery(filter, matches, false, false)
}

// TestStampedOriginSummaryUsesLiveOriginStampsMap pins the #12554 plan guard:
// stamped origin summaries and managed-origin list queries resolve active
// satellite stamps once into a materialized JSONB map and tally owner liveness
// through owner_tally (without per-row EXISTS scope SubPlans or cost-inflating
// LATERAL probes), while the early-stop observed list keeps its per-row EXISTS
// probe without building live_origin_stamps.
func TestStampedOriginSummaryUsesLiveOriginStampsMap(t *testing.T) {
	t.Parallel()

	for _, allScopes := range []bool{true, false} {
		var repos, scopes []string
		if !allScopes {
			repos = []string{"repository:infra"}
			scopes = []string{"aws:cloud:123456789012:us-east-1:s3"}
		}
		for _, filter := range []CloudResourceSummaryFilter{
			{GroupBy: "management_origin", Limit: 50, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes},
			{GroupBy: "resource_type", ManagementOrigin: "observed", Limit: 50, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes},
			{GroupBy: "resource_type", ManagementOrigin: "applied", Limit: 50, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes},
			{GroupBy: "resource_type", ManagementOrigin: "declared", Limit: 50, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes},
		} {
			sql, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
			if !strings.Contains(sql, "live_origin_stamps AS MATERIALIZED (") || !strings.Contains(sql, "jsonb_object_agg(") {
				t.Fatalf("allScopes=%v filter=%+v missing materialized live_origin_stamps JSONB map:\n%s", allScopes, filter, sql)
			}
			if strings.Contains(sql, "EXISTS (\n    SELECT 1 FROM ingestion_scopes AS scope") {
				t.Fatalf("allScopes=%v filter=%+v still embeds per-row EXISTS scope SubPlan:\n%s", allScopes, filter, sql)
			}
			if !strings.Contains(sql, "FROM owner_tally AS tally") || strings.Contains(sql, "FROM owner_tally AS tally\n  JOIN LATERAL (") {
				t.Fatalf("allScopes=%v filter=%+v grouped CTE must join owner_tally without a JIT-triggering LATERAL:\n%s", allScopes, filter, sql)
			}
			if filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared" {
				if !strings.Contains(sql, "candidate_owners AS MATERIALIZED (") {
					t.Fatalf("allScopes=%v filter=%+v does not materialize candidate_owners:\n%s", allScopes, filter, sql)
				}
			}
		}
		appliedList, _ := buildCloudResourceOriginListQuery(CloudResourceListPageFilter{
			ManagementOrigin: "applied", Limit: 51, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes,
		}, cloudResourceFactMatches{}, true, true)
		if !strings.Contains(appliedList, "live_origin_stamps AS MATERIALIZED (") || !strings.Contains(appliedList, "candidate_owners AS MATERIALIZED (") {
			t.Fatalf("allScopes=%v stamped applied list missing materialized live_origin_stamps / candidate_owners:\n%s", allScopes, appliedList)
		}
		observedList, _ := buildCloudResourceOriginListQuery(CloudResourceListPageFilter{
			ManagementOrigin: "observed", Limit: 51, AllScopes: allScopes, AllowedRepositoryIDs: repos, AllowedScopeIDs: scopes,
		}, cloudResourceFactMatches{}, true, true)
		if strings.Contains(observedList, "live_origin_stamps") {
			t.Fatalf("allScopes=%v early-stop stamped observed list must not build live_origin_stamps:\n%s", allScopes, observedList)
		}
	}
}
