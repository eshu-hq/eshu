// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestInstalledAdvisoryTargetsDomainFamilyDriftGuard pins #13040 partition
// pruning across every fact_records scan in installed_advisory_targets.go:
// each inline fact_kind literal must resolve via
// facts.DomainFamilyForFactKind to the exact domain_family asserted beside
// it. The query has FIVE fact_records scans (not four): the os_package
// rotation read, the sbom.component read, the
// reducer_sbom_attestation_attachment JOIN (reducer_derived — stamping
// supply_chain there would silently zero out SBOM targets), and the two
// UNION arms of the narrowed package-id read.
func TestInstalledAdvisoryTargetsDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	type site struct {
		query  string
		alias  string
		kind   string
		family string
	}
	rotation := listOSPackageAdvisoryTargetsQuery()
	sbom := listSBOMComponentAdvisoryTargetsQuery()
	narrowed := listOSPackageAdvisoryTargetsForPackagesQuery()

	sites := []site{
		{rotation, "fact", "vulnerability.os_package", "supply_chain"},
		{sbom, "component", "sbom.component", "supply_chain"},
		{sbom, "attachment", "reducer_sbom_attestation_attachment", "reducer_derived"},
		{narrowed, "fact", "vulnerability.os_package", "supply_chain"},
		{narrowed, "fact", "vulnerability.os_package", "supply_chain"},
	}

	for i, s := range sites {
		resolved, err := facts.DomainFamilyForFactKind(s.kind)
		if err != nil {
			t.Fatalf("site %d: DomainFamilyForFactKind(%q): %v", i, s.kind, err)
		}
		if resolved != s.family {
			t.Errorf("site %d: kind %q resolves to %q, want pinned %q (update the SQL predicate if the kind crossed families)", i, s.kind, resolved, s.family)
		}
		want := s.alias + ".domain_family = '" + s.family + "'"
		if !strings.Contains(s.query, want) {
			t.Errorf("site %d: query missing bare literal %q", i, want)
		}
		if strings.Contains(s.query, s.alias+".domain_family IS NULL") ||
			strings.Contains(s.query, "OR "+s.alias+".domain_family") ||
			strings.Contains(s.query, "OR domain_family") {
			t.Errorf("site %d: query must carry a bare literal predicate, never an OR/IS NULL fallback", i)
		}
	}

	// The narrowed UNION read must carry the predicate in BOTH arms: one
	// arm without it would scan the whole partition on every page.
	if got := strings.Count(narrowed, "fact.domain_family = 'supply_chain'"); got != 2 {
		t.Errorf("narrowed query has %d supply_chain predicates, want 2 (one per UNION arm)", got)
	}
	// The rotation read must carry exactly one os_package predicate.
	if got := strings.Count(rotation, "fact.domain_family = 'supply_chain'"); got != 1 {
		t.Errorf("rotation query has %d supply_chain predicates, want 1", got)
	}
	// The SBOM read must carry the component predicate and the
	// reducer_derived attachment predicate, and must NOT stamp the
	// attachment arm supply_chain.
	if got := strings.Count(sbom, "component.domain_family = 'supply_chain'"); got != 1 {
		t.Errorf("sbom query has %d component supply_chain predicates, want 1", got)
	}
	if got := strings.Count(sbom, "attachment.domain_family = 'reducer_derived'"); got != 1 {
		t.Errorf("sbom query has %d attachment reducer_derived predicates, want 1", got)
	}
	if strings.Contains(sbom, "attachment.domain_family = 'supply_chain'") {
		t.Error("sbom query stamps attachment.domain_family = 'supply_chain': attestation rows live in reducer_derived and SBOM targets would silently zero out")
	}
}
