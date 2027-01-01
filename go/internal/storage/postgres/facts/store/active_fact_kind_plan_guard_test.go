// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"
	"testing"
)

// TestDecodeIdentityPagePlanActiveFactKindIndexRequiresKeyBounds pins that
// partitioned fact_records_*_active_fact_kind_idx counts as a healthy identity
// stream drive only when Index Cond bounds both scope_id and generation_id
// (PostgreSQL 18 B-tree skip scan over the 7-arm OR identity filter emits
// (scope_id = generation.scope_id) AND (generation_id = generation.generation_id)
// without leading domain_family or fact_kind). Dropping either scope_id or
// generation_id must fail closed.
func TestDecodeIdentityPagePlanActiveFactKindIndexRequiresKeyBounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		indexCond      string
		wantAccepted   bool
		wantFlaggedLen int
	}{
		{
			name:           "skip_scan_scope_and_generation_accepted",
			indexCond:      "((scope_id = generation.scope_id) AND (generation_id = generation.generation_id))",
			wantAccepted:   true,
			wantFlaggedLen: 0,
		},
		{
			name:           "full_four_column_cond_accepted",
			indexCond:      "((domain_family = 'kubernetes_runtime'::text) AND (fact_kind = 'oci_registry.image_tag_observation'::text) AND (scope_id = scope.scope_id) AND (generation_id = scope.active_generation_id))",
			wantAccepted:   true,
			wantFlaggedLen: 0,
		},
		{
			name:           "missing_scope_id_rejected",
			indexCond:      "((fact_kind = 'oci_registry.image_tag_observation'::text) AND (generation_id = scope.active_generation_id))",
			wantAccepted:   false,
			wantFlaggedLen: 1,
		},
		{
			name:           "missing_generation_id_rejected",
			indexCond:      "((fact_kind = 'oci_registry.image_tag_observation'::text) AND (scope_id = scope.scope_id))",
			wantAccepted:   false,
			wantFlaggedLen: 1,
		},
		{
			name:           "kind_only_rejected",
			indexCond:      "((domain_family = 'kubernetes_runtime'::text) AND (fact_kind = 'oci_registry.image_tag_observation'::text))",
			wantAccepted:   false,
			wantFlaggedLen: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := []byte(`[{
				"Plan": {
					"Node Type": "Index Scan",
					"Relation Name": "fact_records_kubernetes_runtime",
					"Index Name": "fact_records_kubernetes_runtime_active_fact_kind_idx",
					"Index Cond": "` + tc.indexCond + `"
				}
			}]`)
			plan := decodeIdentityPagePlan(t, raw)
			if plan.scopeGenIndexScan != tc.wantAccepted || len(plan.nonScopeGenFactScan) != tc.wantFlaggedLen {
				t.Fatalf("scopeGenIndexScan=%v (want %v), nonScopeGenFactScan=%v (want len %d)",
					plan.scopeGenIndexScan, tc.wantAccepted, plan.nonScopeGenFactScan, tc.wantFlaggedLen)
			}
		})
	}
}

// TestCrossplaneCompositionPlanProblem pins crossplaneCompositionPlanProblem
// against false-green regressions: fact_records_code_active_fact_kind_idx is
// accepted only when Index Cond bounds fact_kind, scope_id, and generation_id
// on fact_records_code (with or without leading domain_family), and Seq Scan
// or non-code partition scans fail closed.
func TestCrossplaneCompositionPlanProblem(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		plan        string
		wantProblem string
	}{
		{
			name: "scope_gen_index_accepted",
			plan: `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_scope_id_generation_id_fact_kind_observed_idx"}}]`,
		},
		{
			name: "bounded_active_fact_kind_idx_with_domain_family_accepted",
			plan: `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_active_fact_kind_idx","Index Cond":"((domain_family = 'code'::text) AND (fact_kind = 'content_entity'::text) AND (scope_id = 'comp-plan-scope'::text) AND (generation_id = scope.active_generation_id))"}}]`,
		},
		{
			name: "bounded_active_fact_kind_idx_without_domain_family_accepted",
			plan: `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_active_fact_kind_idx","Index Cond":"((fact_kind = 'content_entity'::text) AND (scope_id = 'comp-plan-scope'::text) AND (generation_id = scope.active_generation_id))"}}]`,
		},
		{
			name:        "missing_fact_kind_rejected",
			plan:        `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_active_fact_kind_idx","Index Cond":"((scope_id = 'comp-plan-scope'::text) AND (generation_id = scope.active_generation_id))"}}]`,
			wantProblem: "does not use an existing scope-generation index",
		},
		{
			name:        "missing_scope_id_rejected",
			plan:        `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_active_fact_kind_idx","Index Cond":"((fact_kind = 'content_entity'::text) AND (generation_id = scope.active_generation_id))"}}]`,
			wantProblem: "does not use an existing scope-generation index",
		},
		{
			name:        "missing_generation_id_rejected",
			plan:        `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_code","Index Name":"fact_records_code_active_fact_kind_idx","Index Cond":"((fact_kind = 'content_entity'::text) AND (scope_id = 'comp-plan-scope'::text))"}}]`,
			wantProblem: "does not use an existing scope-generation index",
		},
		{
			name:        "seq_scan_rejected",
			plan:        `[{"Plan":{"Node Type":"Seq Scan","Relation Name":"fact_records_code"}}]`,
			wantProblem: "sequentially scans a fact_records relation",
		},
		{
			name:        "wrong_partition_rejected",
			plan:        `[{"Plan":{"Node Type":"Index Scan","Relation Name":"fact_records_supply_chain","Index Name":"fact_records_supply_chain_active_fact_kind_idx","Index Cond":"((fact_kind = 'content_entity'::text) AND (scope_id = 's'::text) AND (generation_id = 'g'::text))"}}]`,
			wantProblem: "does not prune to fact_records_code; reached fact_records_supply_chain",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := crossplaneCompositionPlanProblem(t, tc.plan)
			if tc.wantProblem == "" && got != "" {
				t.Fatalf("got problem %q, want empty", got)
			}
			if tc.wantProblem != "" && !strings.Contains(got, tc.wantProblem) {
				t.Fatalf("got problem %q, want substring %q", got, tc.wantProblem)
			}
		})
	}
}
