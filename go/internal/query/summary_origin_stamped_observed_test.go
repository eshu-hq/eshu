// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"
	"testing"
)

// stampedObservedListPlanViolations reports how a stamped
// management_origin=observed list plan breaks the #12563 shape: a whole-plan
// cost at or over the default jit_above_cost (the lateral IS NULL filters
// estimated 1 owner, so the LIMIT 51 plan priced as a full scan at 3.48M and
// paid ~470 ms of JIT for a sub-millisecond early-stop), or a JIT section in
// the executed plan.
func stampedObservedListPlanViolations(plan string) []string {
	bad := stampedManagedPlanViolations(plan)
	if strings.Contains(plan, "\nJIT:") {
		bad = append(bad, "compiled JIT code")
	}
	return bad
}

// TestStampedObservedListFiltersTfstateWithAntiJoin pins #12563: the stamped
// observed list tests the two tfstate legs with NOT EXISTS, not by filtering a
// LEFT JOIN LATERAL's constant column with IS NULL, and keeps the two identity
// laterals its origin precedence needs. The applied list, which reads the
// legs as a value, and the legacy fact_records observed list stay on laterals.
func TestStampedObservedListFiltersTfstateWithAntiJoin(t *testing.T) {
	t.Parallel()

	scoped := CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 51, AllowedScopeIDs: []string{"scope-a"}, AllowedRepositoryIDs: []string{"repo-a"}}
	all := CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 51, AllScopes: true}
	for name, filter := range map[string]CloudResourceListPageFilter{"all_scopes": all, "scoped": scoped} {
		sqlText, _ := buildCloudResourceOriginListQuery(filter, cloudResourceFactMatches{}, true, true)
		for _, want := range []string{"AS id_uid ON TRUE", "AS id_raw ON TRUE", "inp.leg = 'tfstate_arn'", "inp.leg = 'tfstate_mc'"} {
			if !strings.Contains(sqlText, want) {
				t.Errorf("%s: observed list missing %q:\n%s", name, want, sqlText)
			}
		}
		if got := strings.Count(sqlText, "NOT EXISTS ("); got != 2 {
			t.Errorf("%s: observed list has %d NOT EXISTS probes, want 2 (tfstate_arn, tfstate_mc):\n%s", name, got, sqlText)
		}
		for _, banned := range []string{"AS st_arn", "AS st_mc", "st_arn.matched", "st_mc.matched"} {
			if strings.Contains(sqlText, banned) {
				t.Errorf("%s: observed list still filters a tfstate lateral (%q):\n%s", name, banned, sqlText)
			}
		}
		// The anti-join probes must not carry the lateral's LIMIT 1 pick:
		// existence needs no row cap and the planner costs it as a semi/anti join.
		// Fail closed when the probes are missing, so the check cannot pass on
		// an empty remainder.
		_, probes, found := strings.Cut(sqlText, "NOT EXISTS (")
		if !found {
			t.Fatalf("%s: observed list has no NOT EXISTS probe to check:\n%s", name, sqlText)
		}
		if strings.Contains(probes, "LIMIT 1\n") {
			t.Errorf("%s: NOT EXISTS probe carries a LIMIT 1:\n%s", name, probes)
		}
	}

	// Positive pair: the shapes that read the tfstate legs as a value keep
	// their laterals byte-for-byte.
	applied := CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 51, AllScopes: true}
	appliedSQL, _ := buildCloudResourceOriginListQuery(applied, cloudResourceFactMatches{}, true, true)
	if !strings.Contains(appliedSQL, "AS st_arn ON TRUE") || !strings.Contains(appliedSQL, "AS st_mc ON TRUE") || strings.Contains(appliedSQL, "NOT EXISTS (") {
		t.Errorf("applied list must keep the tfstate laterals:\n%s", appliedSQL)
	}
	legacySQL, _ := buildCloudResourceOriginListQuery(all, cloudResourceFactMatches{}, true, false)
	if !strings.Contains(legacySQL, "st_arn.matched IS NULL") || strings.Contains(legacySQL, "NOT EXISTS (") {
		t.Errorf("legacy fact_records observed list must keep the lateral IS NULL filter:\n%s", legacySQL)
	}
}

// TestStampedObservedListPlanViolationsBoundsPlanShape pins the #12563 plan
// check: cost under jit_above_cost and no executed JIT section.
func TestStampedObservedListPlanViolationsBoundsPlanShape(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		plan string
		want int
	}{
		"before_fix_priced_as_full_scan": {"Limit  (cost=0.84..3481070.00 rows=1 width=48) (actual time=0.1..0.5 rows=51.00 loops=1)\nPlanning Time: 1 ms\nJIT:\n  Functions: 40", 2},
		"anti_join_under_cost":           {"Limit  (cost=0.84..4817.00 rows=51 width=48) (actual time=0.1..0.5 rows=51.00 loops=1)\n  ->  Nested Loop Anti Join  (cost=0.84..4800.00 rows=41383 width=48)\nPlanning Time: 1 ms", 0},
		"cheap_plan_but_jit_ran":         {"Limit  (cost=0.84..4817.00 rows=51 width=48) (actual time=0.1..0.5 rows=51.00 loops=1)\nJIT:\n  Functions: 4", 1},
	} {
		if got := stampedObservedListPlanViolations(tc.plan); len(got) != tc.want {
			t.Errorf("%s: violations %q, want %d", name, got, tc.want)
		}
	}
}
