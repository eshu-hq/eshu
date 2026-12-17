// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// packageHolderEcoIndex is the #11376 ecosystem-anchored partial index the
// package-keyed holder read must plan on. It leads with the folded ecosystem
// expression byte-identical to FindPackageHolderCandidatesQuery's predicate,
// then the active-generation join columns, over active
// vulnerability.affected_package rows only.
const packageHolderEcoIndex = "fact_records_vuln_pkg_eco_scope_gen_active_idx"

// packageHolderEcoLeafPkey matches a post-522 leaf primary-key probe
// (fact_records_<family>_pkey), the partitioned rendering of the banned
// monolithic fact_records_pkey range scan.
var packageHolderEcoLeafPkey = regexp.MustCompile(`fact_records_[a-z0-9]+_[a-z0-9_]*pkey`)

// packageHolderEcoPlanViolation returns why plan is not the bounded
// active-scope-driven ecosystem-anchored shape (#11376/#10643 Stage 1), or ""
// when it is. The plan must materialize active ingestion_scopes and drive a
// Nested Loop into packageHolderEcoIndex with the folded ecosystem expression,
// scope_id, and generation_id all in one Index Cond line, with no ecosystem
// heap filter, no Merge Join over superseded generations, and no sequential or
// primary-key scan of fact_records.
func packageHolderEcoPlanViolation(plan string) string {
	for _, banned := range []string{"Seq Scan on fact_records", "fact_records_pkey", "Merge Join"} {
		if strings.Contains(plan, banned) {
			return fmt.Sprintf("plan reads %q", banned)
		}
	}
	// "Seq Scan on fact_records" already substring-matches leaf scans
	// ("Seq Scan on fact_records_supply_chain"), but the monolithic pkey ban
	// misses leaf pkeys, so match those explicitly.
	if m := packageHolderEcoLeafPkey.FindString(plan); m != "" {
		return fmt.Sprintf("plan reads %q", m)
	}
	if !strings.Contains(plan, "ingestion_scopes") {
		return "plan drops the active-generation join to ingestion_scopes"
	}
	if !strings.Contains(plan, "Nested Loop") {
		return "plan drops the Nested Loop over active_scopes"
	}
	if !strings.Contains(plan, packageHolderEcoIndex) {
		return fmt.Sprintf("plan does not read %s", packageHolderEcoIndex)
	}
	keyed := false
	for _, line := range strings.Split(plan, "\n") {
		cond := strings.TrimSpace(line)
		if strings.HasPrefix(cond, "Filter:") && strings.Contains(cond, "payload ->> 'ecosystem'") {
			return "the ecosystem lookup is a heap filter, not an index condition"
		}
		if strings.HasPrefix(cond, "Index Cond:") &&
			strings.Contains(cond, "payload ->> 'ecosystem'") &&
			strings.Contains(cond, "scope_id = scope.scope_id") &&
			strings.Contains(cond, "generation_id = scope.active_generation_id") {
			keyed = true
		}
	}
	if !keyed {
		return "no Index Cond line holds the ecosystem expression with scope_id and generation_id"
	}
	return ""
}

// TestPackageHolderEcoPlanViolationShapes seeds the plan-shape assertion
// with the good plans (green) and the bad ones (red), so the live plan test
// cannot pass by copying one planner choice. The red plans cover the #11376
// whole-index bitmap, the #10643 Merge Join over superseded generations, and
// heap-filtered ecosystem scans.
func TestPackageHolderEcoPlanViolationShapes(t *testing.T) {
	t.Parallel()

	ecoCond := "(((lower((btrim((payload ->> 'ecosystem'::text)))::text))::text = ecos.eco)"
	ecoIndexScan := `Nested Loop
  CTE active_scopes
    ->  Seq Scan on ingestion_scopes scope_1
  ->  Nested Loop
        ->  CTE Scan on active_scopes scope
        ->  Index Scan using fact_records_vuln_pkg_eco_scope_gen_active_idx on fact_records fact
              Index Cond: (` + ecoCond + ` AND (scope_id = scope.scope_id) AND (generation_id = scope.active_generation_id))
`
	ecoMergeJoin := `Merge Join
  ->  Sort
        ->  Index Scan using fact_records_vuln_pkg_eco_scope_gen_active_idx on fact_records fact
              Index Cond: (((lower((btrim((payload ->> 'ecosystem'::text)))::text))::text = ANY ('{npm,node}'::text[])))
  ->  Sort
        ->  Seq Scan on ingestion_scopes scope
`
	breachBitmap := `Nested Loop
  ->  Seq Scan on ingestion_scopes scope
  ->  Bitmap Heap Scan on fact_records fact
        Recheck Cond: ((fact_kind = 'vulnerability.affected_package'::text) AND (NOT is_tombstone))
        Filter: (((lower((btrim((payload ->> 'ecosystem'::text)))::text))::text = ecos.eco))
        ->  Bitmap Index Scan on fact_records_vulnerability_affected_package_active_scan_idx
              Index Cond: ((scope_id = scope.scope_id) AND (generation_id = scope.active_generation_id))
`
	join := `Nested Loop
  ->  Seq Scan on ingestion_scopes scope
`

	tests := []struct {
		name string
		plan string
		want string // substring of the violation; "" is green
	}{
		{"active-scopes Nested Loop with eco+scope+gen in Index Cond", ecoIndexScan, ""},
		{"post-522 leaf rendering of the pinned shape", strings.Replace(ecoIndexScan, "on fact_records fact", "on fact_records_supply_chain fact", 1), ""},
		{"superseded-generations Merge Join", ecoMergeJoin, "Merge Join"},
		{"whole-index bitmap with the ecosystem as a heap filter", breachBitmap, "does not read fact_records_vuln_pkg_eco_scope_gen_active_idx"},
		{"right index but the ecosystem is a heap filter", ecoIndexScan + "              Filter: ((payload ->> 'ecosystem'::text) = 'npm'::text)\n", "heap filter"},
		{"Index Cond without the ecosystem expression", join + `  ->  Index Scan using fact_records_vuln_pkg_eco_scope_gen_active_idx on fact_records fact
        Index Cond: ((scope_id = scope.scope_id) AND (generation_id = scope.active_generation_id))
`, "no Index Cond line holds the ecosystem expression"},
		{"Index Cond without scope_id/generation_id", join + `  ->  Index Scan using fact_records_vuln_pkg_eco_scope_gen_active_idx on fact_records fact
        Index Cond: (` + ecoCond + `)
`, "no Index Cond line holds the ecosystem expression with scope_id and generation_id"},
		{"sequential scan of fact_records", join + "  ->  Seq Scan on fact_records fact\n", "Seq Scan on fact_records"},
		{"sequential scan of a post-522 leaf", join + "  ->  Seq Scan on fact_records_supply_chain fact\n", "Seq Scan on fact_records"},
		{"primary-key range", join + `  ->  Index Scan using fact_records_pkey on fact_records fact
        Index Cond: (fact_id = 'x'::text)
`, "fact_records_pkey"},
		{"leaf primary-key range", join + `  ->  Index Scan using fact_records_supply_chain_pkey on fact_records_supply_chain fact
        Index Cond: (fact_id = 'x'::text)
`, "fact_records_supply_chain_pkey"},
		{"active-generation join dropped", `Nested Loop
  ->  Index Scan using fact_records_vuln_pkg_eco_scope_gen_active_idx on fact_records fact
        Index Cond: (` + ecoCond + ` AND (scope_id = scope.scope_id) AND (generation_id = scope.active_generation_id))
`, "drops the active-generation join"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := packageHolderEcoPlanViolation(tt.plan)
			if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
				t.Fatalf("packageHolderEcoPlanViolation() = %q, want containing %q", got, tt.want)
			}
		})
	}
}
