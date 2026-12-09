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

		routes := map[string]string{
			"legacy":             InventoryQuery(expr),
			"supports_grant":     InventorySupportsQuery(expr),
			"supports_image":     inventoryImageQuery(expr),
			"winners":            AggregateWinnersInventoryQuery(expr),
			"winners_supplement": AggregateSupplementInventoryQuery(expr),
		}
		for routeName, sqlText := range routes {
			if !strings.Contains(sqlText, tc.wantExpr) {
				t.Errorf("route %s missing group expression %q", routeName, tc.wantExpr)
			}
			if !strings.Contains(sqlText, tc.wantCol) {
				t.Errorf("route %s missing projected column %q", routeName, tc.wantCol)
			}
		}
	}
}
