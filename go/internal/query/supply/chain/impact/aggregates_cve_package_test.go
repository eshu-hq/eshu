// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

func TestInventoryDimensionsCVEAndPackageAcrossAllFiveReadRoutes(t *testing.T) {
	t.Parallel()

	dims := []struct {
		dim      InventoryDimension
		wantExpr string
		wantCol  string
	}{
		{InventoryByCVE, "COALESCE(NULLIF(fact.cve_id, ''), 'unknown')", "cve_id"},
		{InventoryByPackage, "COALESCE(NULLIF(fact.package_id, ''), 'unknown')", "package_id"},
	}

	for _, tc := range dims {
		expr, err := supplyChainImpactInventoryGroupExpression(tc.dim)
		if err != nil {
			t.Fatalf("supplyChainImpactInventoryGroupExpression(%q) error = %v", tc.dim, err)
		}
		if expr != tc.wantExpr {
			t.Fatalf("groupExpr(%q) = %q, want %q", tc.dim, expr, tc.wantExpr)
		}

		routes := []struct {
			name        string
			sqlText     string
			selectCTEs  []string
			outerSource string
		}{
			{
				name:        "legacy",
				sqlText:     InventoryQuery(expr),
				selectCTEs:  []string{"source_candidates AS (", "joined_winners AS (", "canonical_facts AS ("},
				outerSource: "FROM canonical_facts AS fact",
			},
			{
				name:        "supports_grant",
				sqlText:     InventorySupportsQuery(expr),
				selectCTEs:  []string{"source_candidates AS (", "joined_winners AS (", "canonical_facts AS ("},
				outerSource: "FROM canonical_facts AS fact",
			},
			{
				name:        "supports_image",
				sqlText:     inventoryImageQuery(expr),
				selectCTEs:  []string{"source_candidates AS (", "joined_winners AS (", "canonical_facts AS ("},
				outerSource: "FROM canonical_facts AS fact",
			},
			{
				name:        "winners",
				sqlText:     AggregateWinnersInventoryQuery(expr),
				selectCTEs:  []string{"aggregate_winners AS NOT MATERIALIZED ("},
				outerSource: "FROM aggregate_winners AS fact",
			},
			{
				name:        "winners_supplement",
				sqlText:     AggregateSupplementInventoryQuery(expr),
				selectCTEs:  []string{"winners_branch AS NOT MATERIALIZED (", "branch_b AS (", "aggregate_winners AS NOT MATERIALIZED ("},
				outerSource: "FROM aggregate_winners AS fact",
			},
		}

		wantOuterSelect := "SELECT " + tc.wantExpr + " AS bucket, COUNT(*) AS bucket_count"
		for _, route := range routes {
			// Verify every CTE feeding `fact` projects the column inside its SELECT list (not just in WHERE).
			for _, cteMarker := range route.selectCTEs {
				idx := strings.Index(route.sqlText, cteMarker)
				if idx < 0 {
					t.Fatalf("route %s missing CTE marker %q", route.name, cteMarker)
				}
				afterCTE := route.sqlText[idx:]
				fromIdx := strings.Index(afterCTE, "FROM ")
				if fromIdx < 0 {
					t.Fatalf("route %s CTE %q missing FROM clause", route.name, cteMarker)
				}
				selectProjection := afterCTE[:fromIdx]
				if !strings.Contains(selectProjection, tc.wantCol) {
					t.Errorf("route %s CTE %q SELECT projection missing %q:\n%s", route.name, cteMarker, tc.wantCol, selectProjection)
				}
			}

			// Verify outer inventory SELECT projects the group expression as `bucket`
			// from the expected CTE and pairs it with `GROUP BY bucket`.
			outerIdx := strings.LastIndex(route.sqlText, wantOuterSelect)
			if outerIdx < 0 {
				t.Errorf("route %s missing outer SELECT projection %q", route.name, wantOuterSelect)
				continue
			}
			outerClause := route.sqlText[outerIdx:]
			if !strings.Contains(outerClause, route.outerSource) {
				t.Errorf("route %s outer SELECT missing source %q:\n%s", route.name, route.outerSource, outerClause)
			}
			if !strings.Contains(outerClause, "GROUP BY bucket") {
				t.Errorf("route %s outer SELECT missing GROUP BY bucket:\n%s", route.name, outerClause)
			}
		}
	}
}
