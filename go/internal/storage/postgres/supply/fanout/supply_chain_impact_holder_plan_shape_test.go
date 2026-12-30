// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"strings"
	"testing"
)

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
