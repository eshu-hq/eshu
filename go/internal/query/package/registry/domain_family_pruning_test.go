// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

var registryFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?\b`)

// TestPackageRegistryDomainFamilyPruningMatchesFactKind is the #12920/#11944
// fail-closed 1:1 scan-to-predicate drift guard for correlations.go and
// vulnerability_hints_store.go.
func TestPackageRegistryDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		query     string
		qualifier string
		kinds     []string
		wantFam   facts.DomainFamily
	}{
		{
			name:      "listPackageRegistryCorrelationsQuery",
			query:     listPackageRegistryCorrelationsQuery,
			qualifier: "fact",
			kinds:     packageRegistryCorrelationFactKinds(),
			wantFam:   facts.DomainFamilyReducerDerived,
		},
		{
			name:      "listPackageVulnerabilityHintsQuery",
			query:     listPackageVulnerabilityHintsQuery,
			qualifier: "f",
			kinds:     []string{factschema.FactKindPackageRegistryVulnerabilityHint},
			wantFam:   facts.DomainFamilySupplyChain,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if len(tc.kinds) == 0 {
				t.Fatalf("%s: empty fact kinds slice", tc.name)
			}
			for _, kind := range tc.kinds {
				family, err := facts.DomainFamilyForFactKind(kind)
				if err != nil {
					t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
				}
				if family != string(tc.wantFam) {
					t.Fatalf("kind %q maps to %q, want %q", kind, family, tc.wantFam)
				}
			}
			matches := registryFactRecordsScanRE.FindAllStringSubmatchIndex(tc.query, -1)
			if len(matches) != 1 {
				t.Fatalf("%s: fact_records scan count = %d, want 1", tc.name, len(matches))
			}
			window := tc.query[matches[0][0]:]
			predicate := tc.qualifier + ".domain_family = '" + string(tc.wantFam) + "'"
			if got := strings.Count(window, predicate); got != 1 {
				t.Errorf("%s: predicate %q count in bounded window = %d, want 1", tc.name, predicate, got)
			}
		})
	}
}
