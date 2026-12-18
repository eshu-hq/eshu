// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestGHSACopyCTEDomainFamilyPruningMatchesFactKinds is the #11944 drift
// guard for the shared GHSA newest-copy SQL: every fact_records scan in the
// CTE and keep predicate carries the supply_chain pruning predicate that
// facts.DomainFamilyForFactKind assigns to vulnerability.cve and
// vulnerability.affected_package.
func TestGHSACopyCTEDomainFamilyPruningMatchesFactKinds(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"vulnerability.cve", "vulnerability.affected_package"} {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(facts.DomainFamilySupplyChain) {
			t.Fatalf("%q maps to family %q, want supply_chain", kind, family)
		}
	}
	if got := strings.Count(GHSANewestCopyCTE, "domain_family = 'supply_chain'"); got != 2 {
		t.Errorf("GHSANewestCopyCTE supply_chain predicates = %d, want 2", got)
	}
	if got := strings.Count(GHSACopyKeepPredicate, "own_cve.domain_family = 'supply_chain'"); got != 1 {
		t.Errorf("GHSACopyKeepPredicate own_cve predicates = %d, want 1", got)
	}
}
