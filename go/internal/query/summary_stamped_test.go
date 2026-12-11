// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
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

// TestLegacySummaryBuildersRemainForPreMarkerFallback pins that the legacy
// fact-join builders stay shipped (pre-marker fallback and the differential
// test's old-query source): the stamped builders extend, not replace, until
// the stamp backfill marker gates the new path per request.
func TestLegacySummaryBuildersRemainForPreMarkerFallback(t *testing.T) {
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
