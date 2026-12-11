// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// This file holds the plan checks TestCloudResourceOriginStampedScaleLive
// applies to every shape the stamped origin group path serves (#12517).

var (
	stampedPlanRelationRe = regexp.MustCompile(` on (graph_node_owner|ingestion_scopes|scope_generations)\b`)
	stampedPlanLoopsRe    = regexp.MustCompile(`loops=(\d+)`)
)

// stampedGroupPlanViolations reports how an EXPLAIN (ANALYZE, BUFFERS) plan
// breaks the stamped group contract (#12517): no fact_records, a hashed owner
// tally, one pass over the owner ledger, no temp spill, and no scope-table
// probe per owner. The leg picks probe the scope tables once per origin input,
// so maxLegRows (the largest leg, far below the live owner count) bounds
// those; the stamp liveness join runs once per tally row, a few dozen at most.
func stampedGroupPlanViolations(plan string, maxLegRows int) []string {
	var bad []string
	if strings.Contains(plan, "fact_records") {
		bad = append(bad, "touches fact_records")
	}
	// A shrunken owner estimate turns the tally into a Sort under a
	// GroupAggregate, which spills at production cardinality even while this
	// fixture's sort still fits work_mem.
	if node := stampedOwnerTallyNode(plan); node != "HashAggregate" {
		bad = append(bad, fmt.Sprintf("tallies owners with %q, want HashAggregate", node))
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
