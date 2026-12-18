// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package alerts

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestAlertsDomainFamilyPruningMatchesFactKind is the #11944 drift guard
// for the security-alert reconciliation readers: every fact_records scan is
// pruned with the domain_family that facts.DomainFamilyForFactKind assigns
// to the single fact kind these queries can match (the $1 kind parameter is
// only ever bound to the package factKind constant).
func TestAlertsDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()
	family, err := facts.DomainFamilyForFactKind(factKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", factKind, err)
	}
	if family != string(facts.DomainFamilyReducerDerived) {
		t.Fatalf("factKind %q maps to family %q, want reducer_derived", factKind, family)
	}
	predicate := "fact.domain_family = '" + family + "'"
	for name, query := range map[string]string{
		"listQuery":                     listQuery,
		"providerRepositoryScopesQuery": providerRepositoryScopesQuery,
		"aggregateRankingCTE":           aggregateRankingCTE,
		"AggregateRollupSQL":            AggregateRollupSQL,
		"inventoryQueryTemplate":        inventoryQueryTemplate,
	} {
		scans := strings.Count(query, "FROM fact_records AS fact")
		if scans == 0 {
			t.Errorf("%s: no longer scans fact_records", name)
			continue
		}
		if got := strings.Count(query, predicate); got != scans {
			t.Errorf("%s: %q count = %d, want %d (one per fact_records scan)", name, predicate, got, scans)
		}
	}
}
