// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"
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
