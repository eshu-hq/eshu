// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// TestPackageHolderQueriesDomainFamilyDriftGuard pins #13040 partition
// pruning across the THREE fact_records scans in
// supply_chain_impact_package_holders.go. Every scan reads a supply_chain
// kind (vulnerability.affected_package,
// security_alert.repository_alert, sbom.component), so each carries a bare
// `fact.domain_family = 'supply_chain'` literal beside its fact_kind
// predicate (never an OR/IS NULL fallback).
func TestPackageHolderQueriesDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	sites := []struct {
		name   string
		query  string
		kind   string
		family string
	}{
		{"FindPackageHolderCandidatesQuery", supplyevidence.FindPackageHolderCandidatesQuery, "vulnerability.affected_package", "supply_chain"},
		{"findAlertHolderCandidatesQuery", supplyevidence.FindAlertHolderCandidatesQuery, "security_alert.repository_alert", "supply_chain"},
		{"FindSBOMProductHolderCandidatesQuery", supplyevidence.FindSBOMProductHolderCandidatesQuery, "sbom.component", "supply_chain"},
	}

	for _, s := range sites {
		resolved, err := facts.DomainFamilyForFactKind(s.kind)
		if err != nil {
			t.Fatalf("%s: DomainFamilyForFactKind(%q): %v", s.name, s.kind, err)
		}
		if resolved != s.family {
			t.Errorf("%s: kind %q resolves to %q, want pinned %q (update the SQL predicate if the kind crossed families)", s.name, s.kind, resolved, s.family)
		}
		want := "fact.domain_family = '" + s.family + "'"
		if got := strings.Count(s.query, want); got != 1 {
			t.Errorf("%s: has %d occurrences of %q, want exactly 1", s.name, got, want)
		}
		if strings.Contains(s.query, "domain_family IS NULL") ||
			strings.Contains(s.query, "OR fact.domain_family") ||
			strings.Contains(s.query, "OR domain_family") {
			t.Errorf("%s: must carry a bare literal predicate, never an OR/IS NULL fallback", s.name)
		}
	}
}
