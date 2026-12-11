// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// claimIndexScan matches the plan node the shipped claim must use: an index
// scan (or index-only scan) of the (status, received_at, trigger_id) index on
// the aws_freshness_triggers table itself.
var claimIndexScan = regexp.MustCompile(`(?m)^\s*(->\s+)?Index (Only )?Scan using aws_freshness_triggers_status_received_idx on aws_freshness_triggers(\s|$)`)

// planNodeName matches a plan node line ("->  <name>  (cost=..." or a node
// printed without costs) and captures the node name.
var planNodeName = regexp.MustCompile(`^\s*->\s+(.+?)(\s{2}\(|$)`)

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
// shape, or "" when it is inside: the claim's scan subtree must be exactly
// Limit, then LockRows, then an ordered scan of
// aws_freshness_triggers_status_received_idx. Any other node means the plan
// left the pinned shape; a full Sort or a Materialize reads every queued row
// before the limit applies.
func claimPlanProblem(plan string) string {
	subtree, ok := claimScanSubtree(plan)
	if !ok {
		return `no "CTE claimed" node: the claim statement's shape changed`
	}
	var nodes, nodeLines []string
	for _, line := range strings.Split(subtree, "\n") {
		if m := planNodeName.FindStringSubmatch(line); m != nil {
			nodes = append(nodes, m[1])
			nodeLines = append(nodeLines, line)
		}
	}
	if len(nodes) != 3 || nodes[0] != "Limit" || nodes[1] != "LockRows" {
		return fmt.Sprintf("the claim scan subtree is %q, want Limit -> LockRows -> the claim index scan", nodes)
	}
	if !claimIndexScan.MatchString(nodeLines[2]) {
		return "the claim scan does not use Index Scan (or Index Only Scan) using aws_freshness_triggers_status_received_idx"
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
		"no limit":     strings.Replace(shipped, "    ->  Limit  (cost=0.41..45.82 rows=100 width=23) (actual time=10.260..11.899 rows=100.00 loops=1)\n", "", 1),
		"materialize above lockrows": strings.Replace(shipped, "          ->  LockRows",
			"          ->  Materialize  (cost=0.41..4500.00 rows=9804 width=23)\n          ->  LockRows", 1),
		"node between lockrows and scan": strings.Replace(shipped, "                ->  Index Scan using aws_freshness_triggers_status_received_idx",
			"                ->  Result  (cost=0.41..4400.00 rows=9804 width=23)\n                      ->  Index Scan using aws_freshness_triggers_status_received_idx", 1),
		"materialize instead of lockrows": strings.Replace(shipped, "->  LockRows", "->  Materialize", 1),
		"materialize instead of limit":    strings.Replace(shipped, "->  Limit  (cost", "->  Materialize  (cost", 1),
		"lockrows above limit": strings.Replace(strings.Replace(strings.Replace(shipped,
			"->  Limit  (cost", "->  SWAP  (cost", 1),
			"->  LockRows  (cost", "->  Limit  (cost", 1),
			"->  SWAP  (cost", "->  LockRows  (cost", 1),
		"no lockrows": strings.Replace(shipped, "          ->  LockRows  (cost=0.41..4451.63 rows=9804 width=23) (actual time=10.257..11.776 rows=100.00 loops=1)\n", "", 1),
		"same index name on another table": strings.Replace(shipped, "status_received_idx on aws_freshness_triggers  (cost",
			"status_received_idx on aws_freshness_triggers_archive  (cost", 1),
		"seq scan third node with stray index scan text": strings.Replace(shipped,
			"                ->  Index Scan using aws_freshness_triggers_status_received_idx on aws_freshness_triggers  (cost",
			"                ->  Seq Scan on aws_freshness_triggers  (cost=0.00..9000.00 rows=9804 width=23)\n"+
				"                      Index Scan using aws_freshness_triggers_status_received_idx on aws_freshness_triggers\n"+
				"                      Ignored  (cost", 1),
		"node below the claim index scan": strings.Replace(shipped,
			"                      Filter: ((not_before IS NULL)",
			"                      ->  Seq Scan on aws_freshness_triggers_archive  (cost=0.00..9000.00 rows=9804 width=23)\n"+
				"                      Filter: ((not_before IS NULL)", 1),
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
