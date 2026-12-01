// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"strings"
	"testing"
)

// holderKeyRangePlanViolation returns why plan is not the #10643 key-range
// shape on the supports table, or "" when it is:
//   - No sequential or primary-key scan of the supports table.
//   - Bounded statement (open=false): token-bucket only — reads holderTokensIdx
//     with the foreign-member token overlap in Index Cond, no fact_id bound, and
//     no cve_id/advisory_id scan.
//   - Open statement (open=true): runs WITH RECURSIVE loose index scans once on
//     holderCveScopeGenIdx and holderAdvisoryScopeGenIdx (both Index Only Scan)
//     plus holderTokensIdx with the foreign-member token overlap in Index Cond
//     and no fact_id bound.
func holderKeyRangePlanViolation(plan string, open bool) string {
	for _, banned := range []string{"Seq Scan on " + holderSupportsTbl, holderSupportsTbl + "_pkey"} {
		if strings.Contains(plan, banned) {
			return fmt.Sprintf("plan reads %q", banned)
		}
	}
	if !strings.Contains(plan, holderTokensIdx) {
		return fmt.Sprintf("token arm does not read %s", holderTokensIdx)
	}
	tokenExpr := "eshu_sci_foreign_member_tokens_v4(fact_id, payload) &&"
	tokenKeyed := false
	for _, line := range strings.Split(plan, "\n") {
		cond := strings.TrimSpace(line)
		if strings.HasPrefix(cond, "Filter:") && strings.Contains(cond, tokenExpr) {
			return "token arm: the lookup expression is a heap filter, not an index condition"
		}
		if strings.HasPrefix(cond, "Index Cond:") && strings.Contains(cond, tokenExpr) {
			if strings.Contains(cond, "fact_id >=") || strings.Contains(cond, "fact_id <") {
				return "token arm: the Index Cond carries a fact_id bound the token arm must not have"
			}
			tokenKeyed = true
		}
	}
	if !tokenKeyed {
		return fmt.Sprintf("token arm: no Index Cond line holds %s", tokenExpr)
	}
	if !open {
		if strings.Contains(plan, "Recursive Union") {
			return "bounded token-only statement unexpectedly runs Recursive Union"
		}
		return ""
	}
	if strings.Count(plan, "Recursive Union") < 2 {
		return "open statement does not run both WITH RECURSIVE loose index scans (want 2 Recursive Union nodes)"
	}
	for _, idx := range []string{holderCveScopeGenIdx, holderAdvisoryScopeGenIdx} {
		if !strings.Contains(plan, "Index Only Scan using "+idx) {
			return fmt.Sprintf("open statement does not run Index Only Scan using %s", idx)
		}
	}
	return ""
}

// holderLooseIndexScanPlanViolation returns why plan does not run WITH RECURSIVE
// loose index scans via Index Only Scan on both covering scope_gen indexes.
func holderLooseIndexScanPlanViolation(plan string) string {
	if strings.Count(plan, "Recursive Union") < 2 {
		return "plan does not run both WITH RECURSIVE loose index scans (want 2 Recursive Union nodes)"
	}
	for _, idx := range []string{holderCveScopeGenIdx, holderAdvisoryScopeGenIdx} {
		if !strings.Contains(plan, "Index Only Scan using "+idx) {
			return fmt.Sprintf("plan does not run Index Only Scan using %s", idx)
		}
	}
	return ""
}

// TestHolderKeyRangePlanViolationShapes seeds the plan-shape assertion with the
// good plans (green) and the bad ones (red), so the live plan test cannot pass
// by copying one planner choice or by matching a comment.
func TestHolderKeyRangePlanViolationShapes(t *testing.T) {
	t.Parallel()

	tokenOnly := `Unique
  CTE candidates
    ->  Bitmap Heap Scan on supply_chain_impact_finding_supports support
          ->  Bitmap Index Scan on supply_chain_impact_finding_supports_tokens_idx
                Index Cond: (eshu_sci_foreign_member_tokens_v4(fact_id, payload) && '{1:x}'::text[])
`
	openGood := `Unique
  CTE cve_pairs
    ->  Recursive Union
          ->  Index Only Scan using supply_chain_impact_finding_supports_cve_scope_gen_idx on supply_chain_impact_finding_supports s
          ->  Index Only Scan using supply_chain_impact_finding_supports_cve_scope_gen_idx on supply_chain_impact_finding_supports s_1
  CTE advisory_pairs
    ->  Recursive Union
          ->  Index Only Scan using supply_chain_impact_finding_supports_advisory_scope_gen_idx on supply_chain_impact_finding_supports s_2
          ->  Index Only Scan using supply_chain_impact_finding_supports_advisory_scope_gen_idx on supply_chain_impact_finding_supports s_3
  CTE candidates
    ->  Bitmap Index Scan on supply_chain_impact_finding_supports_tokens_idx
          Index Cond: (eshu_sci_foreign_member_tokens_v4(fact_id, payload) && '{16:x}'::text[])
`

	tests := []struct {
		name string
		plan string
		open bool
		want string
	}{
		{"bounded token-only green", tokenOnly, false, ""},
		{"open loose-scan+token green", openGood, true, ""},
		{"bounded with recursive union rejected", openGood, false, "unexpectedly runs Recursive Union"},
		{"open missing recursive union", tokenOnly, true, "want 2 Recursive Union"},
		{"open missing cve Index Only Scan", strings.ReplaceAll(openGood, "Index Only Scan using "+holderCveScopeGenIdx, "Index Scan using "+holderCveIdx), true, "Index Only Scan using " + holderCveScopeGenIdx},
		{"token arm in heap filter", strings.Replace(tokenOnly, "Index Cond:", "Filter:", 1), false, "heap filter"},
		{"fact_id bound on token arm", strings.Replace(tokenOnly, "'{1:x}'::text[])", "'{1:x}'::text[]) AND (fact_id >= 'a'::text)", 1), false, "token arm must not have"},
		{"primary-key scan", tokenOnly + "  ->  Index Scan using " + holderSupportsTbl + "_pkey\n", false, "_pkey"},
		{"sequential scan", tokenOnly + "  ->  Seq Scan on " + holderSupportsTbl + " support\n", false, "Seq Scan"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := holderKeyRangePlanViolation(tt.plan, tt.open)
			if tt.want == "" {
				if got != "" {
					t.Fatalf("holderKeyRangePlanViolation() = %q, want a green plan", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("holderKeyRangePlanViolation() = %q, want containing %q", got, tt.want)
			}
		})
	}
}
