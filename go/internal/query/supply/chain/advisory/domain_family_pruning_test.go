// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var (
	domainFamilyLiteralRE = regexp.MustCompile(`domain_family = '([a-z_]+)'`)
	factRecordsScanRE     = regexp.MustCompile(`\b(?:FROM|JOIN)\s+fact_records\b`)
	factKindLiteralRE     = regexp.MustCompile(`fact_kind (?:=|IN \(|NOT IN \()\s*'([a-z0-9_.-]+)'|'([a-z][a-z0-9_]*\.[a-z0-9_.-]+)'`)
)

// TestAdvisoryDomainFamilyPruningMatchesFactKinds is the #11944 drift guard
// for the advisory hot readers: every fact_records scan in the catalog and
// evidence queries carries its own domain_family predicate (1:1 scan-to-predicate
// count so a shared CTE cannot mask a missing outer-leg predicate), and every
// fact_kind literal those scans can match maps (via
// facts.DomainFamilyForFactKind) to a family present in the same query. A
// future fact_kind added in a different family without its predicate fails
// here instead of silently dropping rows at read time.
func TestAdvisoryDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()
	queries := map[string]string{
		"ListCatalogQuery":           ListCatalogQuery,
		"ListCatalogFilteredQuery":   ListCatalogFilteredQuery,
		"ListEvidenceQuery":          ListEvidenceQuery,
		"SeedPackageFiveKindLegs":    advisoryEvidenceSeedPackageFiveKindLegs,
		"MatchedPackageFiveKindLegs": advisoryEvidenceMatchedPackageFiveKindLegs,
		"GHSANewestCopyCTE":          advisoryGHSANewestCopyCTE,
		"GHSACopyKeepPredicate":      advisoryGHSACopyKeepPredicate,
	}
	for name, query := range queries {
		matches := domainFamilyLiteralRE.FindAllStringSubmatch(query, -1)
		scans := len(factRecordsScanRE.FindAllStringIndex(query, -1))
		if scans == 0 {
			t.Errorf("%s: no fact_records scan found", name)
			continue
		}
		if len(matches) != scans {
			t.Errorf("%s: domain_family predicate count = %d, want %d (one per fact_records scan)", name, len(matches), scans)
		}
		families := map[string]bool{}
		for _, m := range matches {
			families[m[1]] = true
		}
		if len(families) == 0 {
			t.Errorf("%s: no domain_family predicate found", name)
			continue
		}
		for _, m := range factKindLiteralRE.FindAllStringSubmatch(query, -1) {
			kind := m[1]
			if kind == "" {
				kind = m[2]
			}
			family, err := facts.DomainFamilyForFactKind(kind)
			if err != nil {
				t.Errorf("%s: fact_kind %q has no registered domain family: %v", name, kind, err)
				continue
			}
			if !families[family] {
				t.Errorf("%s: fact_kind %q maps to family %q absent from query predicates %v", name, kind, family, families)
			}
		}
	}
}

// TestAdvisoryEvidenceFactKindsAreSupplyChain guards the parameterized
// evidence legs: ListEvidenceQuery filters fact_kind = ANY($1) intersected
// with a six-kind IN list, and prunes with domain_family = 'supply_chain'.
// Every kind the store binds to $1 must stay in that family.
func TestAdvisoryEvidenceFactKindsAreSupplyChain(t *testing.T) {
	t.Parallel()
	for _, kind := range advisoryEvidenceFactKinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(facts.DomainFamilySupplyChain) {
			t.Errorf("advisoryEvidenceFactKinds entry %q maps to family %q, want supply_chain", kind, family)
		}
	}
	if got := strings.Count(ListEvidenceQuery, "domain_family = 'supply_chain'"); got == 0 {
		t.Error("ListEvidenceQuery lost its supply_chain pruning predicates")
	}
	if got := strings.Count(ListEvidenceQuery, "domain_family = 'reducer_derived'"); got != 2 {
		t.Errorf("ListEvidenceQuery reducer_derived predicates = %d, want 2 (repository probe + scope scan)", got)
	}
}
