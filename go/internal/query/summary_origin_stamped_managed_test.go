// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"
)

// TestStampedManagedSummaryJoinsOriginLegsBySet pins the #12565 shape of the
// stamped management_origin=applied/declared summary: the origin legs resolve
// once into materialized per-key CTEs that owner_tally hash-joins, instead of
// four LIMIT 1 laterals per candidate owner. At the scale fixture
// the laterals cost about 128k of a 148k plan, so every request paid JIT.
// The origin filter stays COALESCE-wrapped so its estimate cannot collapse
// the tally to a few rows and push it onto a sorted GroupAggregate. A
// tfstate match only ever yields applied, so declared skips the tfstate
// legs.
func TestStampedManagedSummaryJoinsOriginLegsBySet(t *testing.T) {
	t.Parallel()

	for _, origin := range []string{"applied", "declared"} {
		for _, allScopes := range []bool{true, false} {
			filter := CloudResourceSummaryFilter{GroupBy: "resource_type", ManagementOrigin: origin, Limit: 50, AllScopes: allScopes}
			if !allScopes {
				filter.AllowedRepositoryIDs = []string{"repository:infra"}
				filter.AllowedScopeIDs = []string{"aws:cloud:123456789012:us-east-1:s3"}
			}
			sql, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
			if strings.Contains(sql, "LATERAL") {
				t.Errorf("%s allScopes=%v: managed summary still probes an origin leg per candidate through a LATERAL:\n%s", origin, allScopes, sql)
			}
			withState := origin == "applied"
			for cte, want := range map[string]bool{
				"active_origin_by_uid AS MATERIALIZED (":    true,
				"active_origin_by_raw AS MATERIALIZED (":    true,
				"active_origin_state_arn AS MATERIALIZED (": withState,
				"active_origin_state_mc AS MATERIALIZED (":  withState,
			} {
				if strings.Contains(sql, cte) != want {
					t.Errorf("%s allScopes=%v: managed summary has %q = %v, want %v:\n%s", origin, allScopes, cte, !want, want, sql)
				}
			}
			if !strings.Contains(sql, "WHERE COALESCE((CASE") {
				t.Errorf("%s allScopes=%v: managed summary origin filter is not COALESCE-wrapped:\n%s", origin, allScopes, sql)
			}
			// Bare, the scoped live-stamp lookups estimate a leg at one row
			// and the tally nested-loops over its CTE scan. There are two
			// identity legs, plus two tfstate legs for applied. With every
			// scope granted the identity and tfstate predicates read the same.
			legsByState := map[bool]int{false: 2, true: 0}
			if withState {
				legsByState[true] = 2
			}
			for _, state := range []bool{false, true} {
				legs := legsByState[state]
				if allScopes {
					legs = legsByState[false] + legsByState[true]
				}
				wrapped := "COALESCE(" + stampedLiveOriginPredicate("inp", allScopes, "$1", state) + ", FALSE)"
				if got := strings.Count(sql, wrapped); got != legs {
					t.Errorf("%s allScopes=%v state=%v: %d leg CTEs carry the COALESCE-wrapped live-stamp predicate, want %d:\n%s", origin, allScopes, state, got, legs, sql)
				}
			}
		}
	}
}
