// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"strings"
	"testing"
)

// claimIndexScan matches the plan node the shipped claim must use: an index
// scan (or index-only scan) of the (status, received_at, trigger_id) index.
var claimIndexScan = regexp.MustCompile(`(?m)^\s*(->\s+)?Index (Only )?Scan using aws_freshness_triggers_status_received_idx on `)

// sortNode matches any sort node (Sort, Incremental Sort) at the start of a
// plan line. It also matches the "Sort Key" and "Sort Method" detail lines,
// which PostgreSQL prints only under a sort node, so either way a match means
// the subtree sorts.
var sortNode = regexp.MustCompile(`(?m)^\s*(->\s+)?(Incremental )?Sort\b`)

// claimScanSubtree returns the plan lines under the "CTE claimed" node, the
// subtree holding the claim's scan, limit, and row lock. ok is false when the
// plan has no such node.
func claimScanSubtree(plan string) (subtree string, ok bool) {
	lines := strings.Split(plan, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "CTE claimed" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		var out []string
		for _, next := range lines[i+1:] {
			if strings.TrimSpace(next) != "" && len(next)-len(strings.TrimLeft(next, " ")) <= indent {
				break
			}
			out = append(out, next)
		}
		return strings.Join(out, "\n"), true
	}
	return "", false
}

// claimPlanProblem returns why a shipped-claim plan is outside the pinned
// shape, or "" when it is inside: the claim's scan subtree must drive the
// LIMIT with an ordered scan of aws_freshness_triggers_status_received_idx and
// must not sort, so the claim stops after the claim limit instead of
// materializing and sorting every queued row.
func claimPlanProblem(plan string) string {
	subtree, ok := claimScanSubtree(plan)
	if !ok {
		return `no "CTE claimed" node: the claim statement's shape changed`
	}
	if !claimIndexScan.MatchString(subtree) {
		return "the claim scan does not use Index Scan (or Index Only Scan) using aws_freshness_triggers_status_received_idx"
	}
	if sortNode.MatchString(subtree) {
		return "the claim scan subtree contains a Sort node"
	}
	return ""
}

// TestClaimPlanProblemPinsIndexScanWithoutSort pins the plan-text matcher the
// scale proof relies on against the plan text PostgreSQL 18 produced for the
// shipped claim, and against plans it must reject.
func TestClaimPlanProblemPinsIndexScanWithoutSort(t *testing.T) {
	const shipped = `Update on aws_freshness_triggers trigger  (cost=46.23..823.32 rows=100 width=158) (actual time=10.867..59.089 rows=100.00 loops=1)
  CTE claimed
    ->  Limit  (cost=0.41..45.82 rows=100 width=23) (actual time=10.260..11.899 rows=100.00 loops=1)
          ->  LockRows  (cost=0.41..4451.63 rows=9804 width=23) (actual time=10.257..11.776 rows=100.00 loops=1)
                ->  Index Scan using aws_freshness_triggers_status_received_idx on aws_freshness_triggers  (cost=0.41..4353.59 rows=9804 width=23) (actual time=10.196..10.943 rows=100.00 loops=1)
                      Index Cond: (status = 'queued'::text)
                      Filter: ((not_before IS NULL) OR (not_before <= '2026-12-10 12:00:00+00'::timestamp with time zone))
  ->  Nested Loop  (cost=0.41..777.50 rows=100 width=158) (actual time=10.375..20.788 rows=100.00 loops=1)
        ->  CTE Scan on claimed  (cost=0.00..2.00 rows=100 width=88) (actual time=10.278..12.628 rows=100.00 loops=1)
        ->  Index Scan using aws_freshness_triggers_pkey on aws_freshness_triggers trigger  (cost=0.41..7.75 rows=1 width=23)
`
	if problem := claimPlanProblem(shipped); problem != "" {
		t.Fatalf("shipped plan rejected: %s", problem)
	}
	indexOnly := strings.Replace(shipped, "Index Scan using aws_freshness_triggers_status_received_idx", "Index Only Scan using aws_freshness_triggers_status_received_idx", 1)
	if problem := claimPlanProblem(indexOnly); problem != "" {
		t.Errorf("index-only scan plan rejected: %s", problem)
	}
	for name, bad := range map[string]string{
		"seq scan": strings.Replace(shipped, "Index Scan using aws_freshness_triggers_status_received_idx", "Seq Scan", 1),
		"bitmap scan": strings.Replace(shipped, "Index Scan using aws_freshness_triggers_status_received_idx on aws_freshness_triggers",
			"Bitmap Heap Scan on aws_freshness_triggers\n                      ->  Bitmap Index Scan on aws_freshness_triggers_status_received_idx", 1),
		"other index": strings.Replace(shipped, "status_received_idx", "delivery_key_idx", 1),
		"sort above scan": strings.Replace(shipped, "->  Index Scan using aws_freshness_triggers_status_received_idx",
			"->  Sort  (cost=1.00..2.00 rows=9804 width=23)\n                      Sort Key: received_at, trigger_id\n                      ->  Index Scan using aws_freshness_triggers_status_received_idx", 1),
		"no claim cte": strings.Replace(shipped, "CTE claimed", "CTE other", 1),
	} {
		if claimPlanProblem(bad) == "" {
			t.Errorf("%s: plan accepted, want a problem", name)
		}
	}
	// A sort outside the claim subtree (for example in the outer UPDATE
	// join) is not the claim scan sorting.
	outer := shipped + "  ->  Sort  (cost=1.00..2.00 rows=1 width=1)\n"
	if problem := claimPlanProblem(outer); problem != "" {
		t.Errorf("sort outside the claim subtree rejected: %s", problem)
	}
}
