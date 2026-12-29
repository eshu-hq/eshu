// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"strings"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// TestSuppressionPackageAnchorsKeepLookalikesApart is the #9584 suppression
// regression: strings.EqualFold treats U+212A (Kelvin sign) as k and U+017F
// (long s) as s, so a package-scoped suppression written for the real package
// hid findings on its lookalike. Package anchors fold ASCII letters only; an
// ASCII case variant still matches.
func TestSuppressionPackageAnchorsKeepLookalikesApart(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		scope     VulnerabilitySuppressionScope
		finding   scfinding.SupplyChainImpactFinding
		wantMatch bool
		wantField string
	}{
		{
			name:      "Kelvin sign package id",
			scope:     VulnerabilitySuppressionScope{PackageID: "npm://registry.npmjs.org/kafka"},
			finding:   scfinding.SupplyChainImpactFinding{PackageID: "npm://registry.npmjs.org/\u212Aafka"},
			wantField: "package_id",
		},
		{
			name:      "long s purl",
			scope:     VulnerabilitySuppressionScope{PURL: "pkg:pypi/requests"},
			finding:   scfinding.SupplyChainImpactFinding{PURL: "pkg:pypi/reque\u017Fts"},
			wantField: "purl",
		},
		{
			name:      "Kelvin sign purl",
			scope:     VulnerabilitySuppressionScope{PURL: "pkg:npm/kafka@1.0.0"},
			finding:   scfinding.SupplyChainImpactFinding{PURL: "pkg:npm/\u212Aafka@1.0.0"},
			wantField: "purl",
		},
		{
			name:      "lookalike suppression against the real package id",
			scope:     VulnerabilitySuppressionScope{PackageID: "npm://registry.npmjs.org/\u212Aafka"},
			finding:   scfinding.SupplyChainImpactFinding{PackageID: "npm://registry.npmjs.org/kafka"},
			wantField: "package_id",
		},
		{
			name:      "lookalike suppression against the real purl",
			scope:     VulnerabilitySuppressionScope{PURL: "pkg:pypi/requeSTS\u017F"},
			finding:   scfinding.SupplyChainImpactFinding{PURL: "pkg:pypi/requestss"},
			wantField: "purl",
		},
		{
			name:      "ASCII case variant package id still matches",
			scope:     VulnerabilitySuppressionScope{PackageID: "nuget://api.nuget.org/v3/index.json/Serilog"},
			finding:   scfinding.SupplyChainImpactFinding{PackageID: "nuget://api.nuget.org/v3/index.json/serilog"},
			wantMatch: true,
		},
		{
			name:      "ASCII case variant purl still matches",
			scope:     VulnerabilitySuppressionScope{PURL: "pkg:PyPI/Requests"},
			finding:   scfinding.SupplyChainImpactFinding{PURL: "pkg:pypi/requests"},
			wantMatch: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			suppression := VulnerabilitySuppression{SuppressionID: "s-9584", Scope: test.scope}
			if got := SuppressionScopeMatchesFinding(test.finding, suppression); got != test.wantMatch {
				t.Fatalf("suppressionScopeMatchesFinding() = %t, want %t", got, test.wantMatch)
			}
			if got := suppressionAdjacent(test.finding, suppression); got != test.wantMatch {
				t.Fatalf("suppressionAdjacent() = %t, want %t", got, test.wantMatch)
			}
			reason := suppressionScopeMismatchReason(test.finding, suppression)
			if test.wantField != "" && !strings.Contains(reason, test.wantField+"=") {
				t.Fatalf("suppressionScopeMismatchReason() = %q, want a %s difference", reason, test.wantField)
			}
		})
	}
}
