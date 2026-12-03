// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

// TestOwnerScopeGrantPredicatesAreIndexableAndDualCompatible pins the #11943
// Stage 1 read contract: every winners and supports query evaluates
// AllowedScopeIDs via an indexable dual-compatible predicate matching
// non-empty owner_scope_id first and falling back to winner_scope_id/scope_id
// only when owner_scope_id = ”, never wrapping owner_scope_id in
// COALESCE(NULLIF(...)) that defeats B-tree indexes.
func TestOwnerScopeGrantPredicatesAreIndexableAndDualCompatible(t *testing.T) {
	t.Parallel()

	groupedWinners, err := groupedInventoryQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventoryQuery: %v", err)
	}
	groupedSupports, err := groupedInventorySupportsQuery(GroupedInventoryByService)
	if err != nil {
		t.Fatalf("groupedInventorySupportsQuery: %v", err)
	}

	winnersQueries := map[string]struct {
		sql        string
		scopeParam string
	}{
		"list findings from winners": {ListFindingsFromWinnersQuery, "$23"},
		"aggregate winners count":    {AggregateWinnersCombinedCountQuery, "$19"},
		"aggregate winners inv":      {AggregateWinnersInventoryQuery("fact.impact_status"), "$19"},
		"grouped inventory winners":  {groupedWinners, "$19"},
	}
	for name, tc := range winnersQueries {
		wantOwner := "(w.owner_scope_id = ANY(" + tc.scopeParam + "::text[]) AND w.owner_scope_id <> '')"
		wantFallback := "(w.owner_scope_id = '' AND w.winner_scope_id = ANY(" + tc.scopeParam + "::text[]))"
		if !strings.Contains(tc.sql, wantOwner) {
			t.Errorf("%s missing indexable owner_scope_id arm %q", name, wantOwner)
		}
		if !strings.Contains(tc.sql, wantFallback) {
			t.Errorf("%s missing empty-owner fallback arm %q", name, wantFallback)
		}
		if strings.Contains(tc.sql, "COALESCE(NULLIF(w.owner_scope_id") {
			t.Errorf("%s wraps owner_scope_id in COALESCE(NULLIF(...)), defeating B-tree index", name)
		}
	}

	supportsGrantQueries := map[string]struct {
		sql        string
		scopeParam string
	}{
		"list findings from supports": {ListFindingsFromSupportsQuery, "$23"},
		"aggregate supports count":    {AggregateSupportsCombinedCountQuery, "$19"},
		"aggregate supports inv":      {InventorySupportsQuery("fact.impact_status"), "$19"},
		"grouped supports":            {groupedSupports, "$19"},
		"explain supports grant":      {ExplainFindingFromSupportsQuery, "$12"},
	}
	for name, tc := range supportsGrantQueries {
		wantOwnerArm := "SELECT * FROM supply_chain_impact_finding_supports WHERE owner_scope_id = ANY(" + tc.scopeParam + "::text[])\n          AND owner_scope_id <> ''"
		wantFallbackArm := "SELECT * FROM supply_chain_impact_finding_supports WHERE scope_id = ANY(" + tc.scopeParam + "::text[])\n          AND owner_scope_id = ''"
		if !strings.Contains(tc.sql, wantOwnerArm) {
			t.Errorf("%s missing owner_scope_id index arm %q", name, wantOwnerArm)
		}
		if !strings.Contains(tc.sql, wantFallbackArm) {
			t.Errorf("%s missing legacy scope_id fallback index arm %q", name, wantFallbackArm)
		}
		if strings.Contains(tc.sql, "COALESCE(NULLIF(owner_scope_id") || strings.Contains(tc.sql, "COALESCE(NULLIF(fact.owner_scope_id") {
			t.Errorf("%s wraps owner_scope_id in COALESCE(NULLIF(...)), defeating B-tree index", name)
		}
	}

	if !strings.Contains(groupedSupportsHiddenSQL, "(hidden_support.owner_scope_id = ANY($19::text[]) AND hidden_support.owner_scope_id <> '')") ||
		!strings.Contains(groupedSupportsHiddenSQL, "(hidden_support.owner_scope_id = '' AND hidden_support.scope_id = ANY($19::text[]))") {
		t.Error("groupedSupportsHiddenSQL missing dual-compatible owner_scope_id predicate")
	}

	for name, sqlText := range map[string]string{
		"explain supports public id": ExplainFindingByPublicIDFromSupportsQuery,
		"explain supports grant":     ExplainFindingFromSupportsQuery,
	} {
		wantOwner := "(fact.owner_scope_id = ANY($12::text[]) AND fact.owner_scope_id <> '')"
		wantFallback := "(fact.owner_scope_id = '' AND fact.scope_id = ANY($12::text[]))"
		if !strings.Contains(sqlText, wantOwner) {
			t.Errorf("%s missing owner_scope_id filter %q", name, wantOwner)
		}
		if !strings.Contains(sqlText, wantFallback) {
			t.Errorf("%s missing fallback filter %q", name, wantFallback)
		}
	}
}
