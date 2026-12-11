// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// This file holds the plan checks TestCloudResourceOriginStampedScaleLive
// applies to every shape the stamped origin group path serves (#12517).

var (
	stampedPlanRelationRe = regexp.MustCompile(` on (graph_node_owner|ingestion_scopes|scope_generations)\b`)
	stampedPlanLoopsRe    = regexp.MustCompile(`loops=(\d+)`)
	stampedPlanEstimateRe = regexp.MustCompile(`\(cost=[0-9.]+\.\.[0-9.]+ rows=(\d+) width=`)
	stampedPlanCostRe     = regexp.MustCompile(`cost=[0-9.]+\.\.([0-9.]+)`)
)

// stampedPlanJITAboveCost is PostgreSQL's default jit_above_cost. A plan whose
// whole-plan cost reaches it compiles JIT code on every request (#12532).
const stampedPlanJITAboveCost = 100000

// stampedPlanCostViolations reports a stamped plan whose whole-plan cost (the
// first plan line, not an inner node) is unreadable or reaches the default
// jit_above_cost. Every stamped origin shape shares this one check.
func stampedPlanCostViolations(plan string) []string {
	top, _, _ := strings.Cut(plan, "\n")
	m := stampedPlanCostRe.FindStringSubmatch(top)
	if m == nil {
		return []string{"has no readable whole-plan cost"}
	}
	cost, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return []string{fmt.Sprintf("has unparseable whole-plan cost %q: %v", m[1], err)}
	}
	if cost >= stampedPlanJITAboveCost {
		return []string{fmt.Sprintf("costs %s, at or over the default jit_above_cost %d", m[1], stampedPlanJITAboveCost)}
	}
	return nil
}

// stampedGroupPlanViolations reports how an EXPLAIN (ANALYZE, BUFFERS) plan
// breaks the stamped group contract (#12517): no fact_records, a hashed owner
// tally estimated well below its input, one pass over the owner ledger, no
// temp spill, and no scope-table probe per owner. The leg picks probe the scope
// tables once per origin input, so maxLegRows (the largest leg, far below the
// live owner count) bounds those; the stamp liveness join runs once per tally
// row, a few dozen at most. The whole-plan cost must also stay below the
// default jit_above_cost (#12532): above it every request pays ~40 ms of JIT
// compilation that the execution never earns back at this fixture's size.
func stampedGroupPlanViolations(plan string, maxLegRows int) []string {
	var bad []string
	if strings.Contains(plan, "fact_records") {
		bad = append(bad, "touches fact_records")
	}
	bad = append(bad, stampedPlanCostViolations(plan)...)
	if !strings.Contains(plan, "CTE live_origin_stamps") {
		bad = append(bad, "missing materialized CTE live_origin_stamps")
	}
	if strings.Contains(plan, "EXISTS(SubPlan") {
		bad = append(bad, "runs per-row EXISTS(SubPlan) scope probes")
	}
	// The tally must hash. Two bad estimates make it sort under a
	// GroupAggregate and spill instead: an owner estimate crushed by a bare
	// equality (the 0.005 default), and a group estimate as large as the input,
	// which flips the plan only once the owner count is high enough. The ratio
	// check catches the second one at this fixture's size.
	if node := stampedOwnerTallyNode(plan); node != "HashAggregate" {
		bad = append(bad, fmt.Sprintf("tallies owners with %q, want HashAggregate", node))
	}
	if tally, input, ok := stampedOwnerTallyEstimates(plan); !ok {
		bad = append(bad, "has no readable owner_tally row estimates")
	} else if tally*5 > input {
		bad = append(bad, fmt.Sprintf("estimates %d tally rows from %d input rows, want at most a fifth", tally, input))
	}
	if strings.Contains(plan, "temp read=") || strings.Contains(plan, "temp written=") {
		bad = append(bad, "spills to temp files")
	}
	ownerScans := 0
	for _, line := range strings.Split(plan, "\n") {
		relation := stampedPlanRelationRe.FindStringSubmatch(line)
		if relation == nil {
			continue
		}
		limit := maxLegRows
		switch {
		case relation[1] == "graph_node_owner":
			ownerScans++
			limit = 1
		case strings.Contains(line, " live_scope ") || strings.Contains(line, " live_generation "):
			limit = 64
		case strings.Contains(line, "Seq Scan"):
			limit = 1
		}
		if limit == 1 && strings.Contains(line, "Parallel ") {
			limit = 3 // loops counts the leader and two workers
		}
		if m := stampedPlanLoopsRe.FindStringSubmatch(line); m != nil {
			if loops, err := strconv.Atoi(m[1]); err != nil || loops > limit {
				bad = append(bad, fmt.Sprintf("scans %s with loops=%s, limit %d", relation[1], m[1], limit))
			}
		}
	}
	if ownerScans != 1 {
		bad = append(bad, fmt.Sprintf("reads graph_node_owner %d times, want once", ownerScans))
	}
	return bad
}

// stampedOwnerTallyEstimates returns the planner's row estimates for the node
// directly under CTE owner_tally and for that node's first input.
func stampedOwnerTallyEstimates(plan string) (tally, input int, ok bool) {
	_, below, found := strings.Cut(plan, "CTE owner_tally\n")
	if !found {
		return 0, 0, false
	}
	estimate := func(line string) (int, bool) {
		m := stampedPlanEstimateRe.FindStringSubmatch(line)
		if m == nil {
			return 0, false
		}
		rows, err := strconv.Atoi(m[1])
		return rows, err == nil
	}
	// A node line starts with an arrow after its indent. Group Key and Filter
	// lines carry the same two characters inside JSON operators.
	nodeDepth := func(line string) int {
		trimmed := strings.TrimLeft(line, " ")
		if !strings.HasPrefix(trimmed, "->") {
			return -1
		}
		return len(line) - len(trimmed)
	}
	lines := strings.Split(below, "\n")
	depth := nodeDepth(lines[0])
	if tally, ok = estimate(lines[0]); !ok || depth < 0 {
		return 0, 0, false
	}
	for _, line := range lines[1:] {
		if nodeDepth(line) > depth {
			input, ok = estimate(line)
			return tally, input, ok
		}
	}
	return 0, 0, false
}

// stampedOwnerTallyNode names the plan node directly under CTE owner_tally,
// or "" when the plan has no such CTE.
func stampedOwnerTallyNode(plan string) string {
	_, below, found := strings.Cut(plan, "CTE owner_tally\n")
	if !found {
		return ""
	}
	node, _, _ := strings.Cut(strings.TrimSpace(below), "  (")
	return strings.TrimPrefix(node, "->  ")
}

// TestStampedGroupPlanViolationsBoundsPlanCost pins the #12532 cost bound: a
// stamped group plan whose whole-plan cost reaches the default jit_above_cost
// (100000) pays JIT compilation on every request, so the check must report it,
// and a plan with no readable top-level cost must not pass unseen.
func TestStampedGroupPlanViolationsBoundsPlanCost(t *testing.T) {
	t.Parallel()

	hasCostViolation := func(plan string) bool {
		for _, v := range stampedGroupPlanViolations(plan, 1) {
			if strings.Contains(v, "jit_above_cost") || strings.Contains(v, "whole-plan cost") {
				return true
			}
		}
		return false
	}
	for name, tc := range map[string]struct {
		plan string
		want bool
	}{
		// Top-level costs observed on the pinned image at the scale fixture:
		// the pre-#12559 leg CTEs and the shape after it.
		"over_jit_above_cost":  {"Limit  (cost=343912.97..343912.98 rows=1 width=48) (actual time=1.0..1.0 rows=1.00 loops=1)", true},
		"at_jit_above_cost":    {"Limit  (cost=99999.00..100000.00 rows=1 width=48) (actual time=1.0..1.0 rows=1.00 loops=1)", true},
		"under_jit_above_cost": {"Limit  (cost=15040.53..15040.54 rows=1 width=48) (actual time=1.0..1.0 rows=1.00 loops=1)", false},
		"no_top_level_cost":    {"Limit\n  ->  Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)", true},
	} {
		if got := hasCostViolation(tc.plan); got != tc.want {
			t.Errorf("%s: cost violation = %v, want %v (violations %v)", name, got, tc.want, stampedGroupPlanViolations(tc.plan, 1))
		}
	}
}
