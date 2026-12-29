// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// TestSupplyChainImpactFilterPreservesIndependentAdvisoryIDs protects the
// existing filter contract: a vulnerability.cve fact contributes its raw
// advisory_id independently of the preferred cve_id identity.
func TestSupplyChainImpactFilterPreservesIndependentAdvisoryIDs(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "cve-1",
			FactKind: chain.VulnerabilityCVEFactKind,
			Payload: map[string]any{
				"cve_id":      "CVE-2026-1234",
				"advisory_id": "GHSA-demo-1111-2222",
				"cvss_score":  7.5,
			},
		},
	}

	filter := SupplyChainImpactFilter(envelopes)

	if got, want := filter.CVEIDs, []string{"CVE-2026-1234"}; !equalSuppressionAnchorSlices(got, want) {
		t.Fatalf("CVEIDs = %v, want %v", got, want)
	}
	if got, want := filter.AdvisoryIDs, []string{"GHSA-demo-1111-2222"}; !equalSuppressionAnchorSlices(got, want) {
		t.Fatalf("AdvisoryIDs = %v, want %v (distinct from cve_id, must not be dropped)", got, want)
	}
}

// TestSupplyChainImpactFilterAdvisoryIDOnlyIsNotEmpty proves a filter
// carrying ONLY AdvisoryIDs is still treated as non-empty.
func TestSupplyChainImpactFilterAdvisoryIDOnlyIsNotEmpty(t *testing.T) {
	t.Parallel()

	filter := SupplyChainImpactFactFilter{AdvisoryIDs: []string{"GHSA-demo-1111-2222"}}
	if filter.Empty() {
		t.Fatalf("filter %#v reported empty, want non-empty so the active-evidence query still runs", filter)
	}
}

// TestSupplyChainImpactFollowUpFilterTracksAdvisoryIDs proves the
// iterative until-stable expansion loop narrows AdvisoryIDs to only the
// not-yet-requested values across passes.
func TestSupplyChainImpactFollowUpFilterTracksAdvisoryIDs(t *testing.T) {
	t.Parallel()

	requested := SupplyChainImpactFactFilter{AdvisoryIDs: []string{"GHSA-demo-1111-2222"}}
	current := SupplyChainImpactFactFilter{AdvisoryIDs: []string{"GHSA-demo-1111-2222", "GHSA-other-9999-8888"}}

	followUp := SupplyChainImpactFollowUpFilter(requested, current)

	if got, want := followUp.AdvisoryIDs, []string{"GHSA-other-9999-8888"}; !equalSuppressionAnchorSlices(got, want) {
		t.Fatalf("follow-up AdvisoryIDs = %v, want %v (only the newly discovered value)", got, want)
	}
}

func equalSuppressionAnchorSlices(got, want []string) bool {
	return slices.Equal(got, want)
}

// TestSupplyChainImpactFilterCollectsAliasIDs proves the alias arm (#10407):
// a vulnerability.cve fact contributes its raw aliases list independently of
// cve_id and advisory_id, blanks are dropped, and an alias-only filter is
// non-empty so the until-stable loop keeps iterating to the fixed point.
func TestSupplyChainImpactFilterCollectsAliasIDs(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "cve-1",
			FactKind: chain.VulnerabilityCVEFactKind,
			Payload: map[string]any{
				"cve_id":      "GHSA-demo-1111-2222",
				"advisory_id": "GHSA-demo-1111-2222",
				"aliases":     []any{"GHSA-demo-1111-2222", "CVE-2026-1234", "  ", ""},
			},
		},
	}

	filter := SupplyChainImpactFilter(envelopes)

	if got, want := filter.AliasIDs, []string{"CVE-2026-1234", "GHSA-demo-1111-2222"}; !equalSuppressionAnchorSlices(got, want) {
		t.Fatalf("AliasIDs = %v, want %v (sorted, blanks dropped)", got, want)
	}
	if got := (SupplyChainImpactFactFilter{AliasIDs: []string{"CVE-2026-1234"}}); got.Empty() {
		t.Fatalf("alias-only filter %#v reported empty, want non-empty so the alias arm still loads", got)
	}
	requested := SupplyChainImpactFactFilter{AliasIDs: []string{"CVE-2026-1234"}}
	current := SupplyChainImpactFactFilter{AliasIDs: []string{"CVE-2026-1234", "CVE-2026-5678"}}
	if followUp := SupplyChainImpactFollowUpFilter(requested, current); !equalSuppressionAnchorSlices(followUp.AliasIDs, []string{"CVE-2026-5678"}) {
		t.Fatalf("follow-up AliasIDs = %v, want only the newly discovered value", followUp.AliasIDs)
	}
}
