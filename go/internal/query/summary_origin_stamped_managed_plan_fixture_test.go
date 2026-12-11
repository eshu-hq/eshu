// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stampedPlanJITAboveCost is PostgreSQL's default jit_above_cost. A plan
// whose whole-plan cost reaches it compiles JIT code on every request.
const stampedPlanJITAboveCost = 100000

var (
	stampedPlanTopCostRe   = regexp.MustCompile(`^\S.*\(cost=[0-9.]+\.\.([0-9.]+) rows=`)
	stampedPlanLegRescanRe = regexp.MustCompile(`CTE Scan on (active_origin_\w+) .*loops=(\d+)\)`)
)

// stampedManagedPlanViolations reports how a stamped
// management_origin=applied/declared summary plan breaks the #12565 shape:
//
//   - The whole-plan cost reaches the default jit_above_cost, or the first
//     plan line has no readable cost. Per-candidate LIMIT 1 origin laterals
//     cost about 4.5 each per candidate, so four of them over the ~7,000
//     candidates the scale fixture estimates put the plan near 148k and every
//     request paid ~60 ms of JIT compilation.
//   - A leg CTE is scanned more than once. The legs must hash-join; a leg
//     whose estimate collapses to a row or two becomes the inner side of a
//     nested loop and is rescanned per candidate (2.2 s on the scoped
//     applied shape).
func stampedManagedPlanViolations(plan string) []string {
	var bad []string
	top, _, _ := strings.Cut(plan, "\n")
	if m := stampedPlanTopCostRe.FindStringSubmatch(top); m == nil {
		bad = append(bad, "has no readable whole-plan cost")
	} else if cost, err := strconv.ParseFloat(m[1], 64); err != nil {
		bad = append(bad, fmt.Sprintf("has unparseable whole-plan cost %q: %v", m[1], err))
	} else if cost >= stampedPlanJITAboveCost {
		bad = append(bad, fmt.Sprintf("costs %s, at or over the default jit_above_cost %d", m[1], stampedPlanJITAboveCost))
	}
	for _, m := range stampedPlanLegRescanRe.FindAllStringSubmatch(plan, -1) {
		if m[2] != "1" {
			bad = append(bad, fmt.Sprintf("rescans leg CTE %s %s times", m[1], m[2]))
		}
	}
	return bad
}

// checkStampedManagedScaleShape runs one stamped applied/declared summary
// shape for TestCloudResourceOriginStampedScaleLive: the groups must equal
// want, the plan must pass stampedManagedPlanViolations, and the warm median
// of five runs must stay inside the 300 ms budget.
func checkStampedManagedScaleShape(
	t *testing.T,
	name string,
	filter CloudResourceSummaryFilter,
	want map[string]int64,
	runGroups func(string, []any) map[string]int64,
	explain func(string, []any) string,
) {
	t.Helper()
	sqlText, args := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
	if groups := runGroups(sqlText, args); len(want) == 0 || !maps.Equal(groups, want) {
		t.Errorf("%s: stamped groups %v, want %v", name, groups, want)
	}
	plan := explain(sqlText, args)
	t.Logf("%s stamped plan:\n%s", name, plan)
	if bad := stampedManagedPlanViolations(plan); len(bad) > 0 {
		t.Errorf("%s: stamped plan %s", name, strings.Join(bad, "; "))
	}
	durations := make([]time.Duration, 0, 5)
	for range 5 {
		start := time.Now()
		_ = runGroups(sqlText, args)
		durations = append(durations, time.Since(start))
	}
	sorted := slices.Sorted(slices.Values(durations))
	t.Logf("%s stamped warm median: %s (runs %v)", name, sorted[len(sorted)/2], durations)
	if sorted[len(sorted)/2] > 300*time.Millisecond {
		t.Errorf("%s: stamped warm median %s exceeds the 300 ms budget", name, sorted[len(sorted)/2])
	}
}

// TestStampedManagedPlanViolationsBoundsPlanShape pins the #12565 checks: the
// cost bound reads the whole-plan cost line (the first plan line), not an
// inner node, and a leg CTE may be scanned once only.
func TestStampedManagedPlanViolationsBoundsPlanShape(t *testing.T) {
	t.Parallel()

	const under = "Limit  (cost=7255.64..7255.65 rows=1 width=48) (actual time=1.0..1.0 rows=1.00 loops=1)"
	for name, tc := range map[string]struct {
		plan string
		want int
	}{
		// Top-level costs observed on the pinned image at the scale fixture:
		// the applied shape after #12559 and the declared shape.
		"over_jit_above_cost":       {"Limit  (cost=148406.69..148406.69 rows=1 width=48) (actual time=194.8..195.0 rows=1.00 loops=1)", 1},
		"at_jit_above_cost":         {"Limit  (cost=99999.00..100000.00 rows=1 width=48) (actual time=1.0..1.0 rows=1.00 loops=1)", 1},
		"under_jit_above_cost":      {under, 0},
		"inner_node_over_top_under": {under + "\n  ->  Nested Loop  (cost=0.00..137140.70 rows=35 width=96)", 0},
		"no_top_level_cost":         {"Limit\n  ->  Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)", 1},
		"leg_scanned_once": {
			under + "\n  ->  CTE Scan on active_origin_state_arn st_arn  (cost=0.00..16.42 rows=821 width=32) (actual time=0.011..1.096 rows=1650.00 loops=1)",
			0,
		},
		"leg_rescanned_per_candidate": {
			under + "\n  ->  CTE Scan on active_origin_state_arn st_arn  (cost=0.00..0.02 rows=1 width=32) (actual time=0.000..0.078 rows=1650.00 loops=3300)",
			1,
		},
	} {
		if got := stampedManagedPlanViolations(tc.plan); len(got) != tc.want {
			t.Errorf("%s: violations %q, want %d", name, got, tc.want)
		}
	}
}
