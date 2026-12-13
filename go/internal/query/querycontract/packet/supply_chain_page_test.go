// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packet

import (
	"fmt"
	"slices"
	"testing"
)

// fiveFactSupplyChainResult is a complete explanation carrying five evidence
// facts, so a two-fact page leaves facts on both sides of the window.
func fiveFactSupplyChainResult() ExplanationResult {
	result := completeSupplyChainResult()
	result.Evidence = nil
	for i := 0; i < 5; i++ {
		result.Evidence = append(result.Evidence, EvidenceFactSummary{
			FactID: fmt.Sprintf("fact-%d", i), FactKind: "vulnerability_advisory",
			SourceSystem: "osv", ObservedAt: "2026-06-18T00:00:00Z",
		})
	}
	return result
}

// assertPacketPartialTruncated checks the window-derived signals the answer,
// bounds, and limitation reasons must carry for an incomplete source layer.
func assertPacketPartialTruncated(t *testing.T, name string, pkt InvestigationEvidencePacket) {
	t.Helper()
	if !pkt.Bounds.Truncated || !slices.Contains(pkt.Bounds.TruncatedLayers, "source_facts") {
		t.Errorf("%s: bounds = %#v, want truncated source_facts", name, pkt.Bounds)
	}
	if !pkt.Answer.Partial {
		t.Errorf("%s: answer.partial = false, want true", name)
	}
	if !slices.Contains(pkt.Answer.UnsupportedReasons, "packet truncated; not all evidence is included") {
		t.Errorf("%s: unsupported reasons = %v, want packet truncated", name, pkt.Answer.UnsupportedReasons)
	}
}

// TestBuildSupplyChainImpactPacketAppliesSourceFactsWindow proves the offset
// window is applied before the answer, truncation signal, validation, and
// packet_id are derived, so distinct pages carry distinct identities.
func TestBuildSupplyChainImpactPacketAppliesSourceFactsWindow(t *testing.T) {
	t.Parallel()

	result := fiveFactSupplyChainResult()
	first, err := BuildSupplyChainImpactPacket(result, scPacketFreshTruth(), &PacketBounds{MaxSourceFacts: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	second, err := BuildSupplyChainImpactPacket(result, scPacketFreshTruth(),
		&PacketBounds{MaxSourceFacts: 2, SourceFactsOffset: 2})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if got := []string{second.SourceFacts[0].FactID, second.SourceFacts[1].FactID}; len(second.SourceFacts) != 2 ||
		got[0] != "fact-2" || got[1] != "fact-3" {
		t.Fatalf("second page facts = %#v, want fact-2, fact-3", second.SourceFacts)
	}
	if first.PacketID == second.PacketID {
		t.Fatalf("pages share packet_id %q", first.PacketID)
	}
	assertPacketPartialTruncated(t, "offset=0", first)
	assertPacketPartialTruncated(t, "offset=2", second)
	if second.Validation.Status != "passed" {
		t.Fatalf("offset page validation = %#v, want passed", second.Validation)
	}
}

// TestBuildSupplyChainImpactPacketWithoutWindowIsUnchanged proves a caller
// that pages nothing keeps a complete, untruncated packet.
func TestBuildSupplyChainImpactPacketWithoutWindowIsUnchanged(t *testing.T) {
	t.Parallel()

	pkt, err := BuildSupplyChainImpactPacket(fiveFactSupplyChainResult(), scPacketFreshTruth(), nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pkt.SourceFacts) != 5 || pkt.Bounds.Truncated {
		t.Fatalf("facts = %d truncated = %v, want 5 untruncated", len(pkt.SourceFacts), pkt.Bounds.Truncated)
	}
}

// TestBuildSupplyChainImpactPacketPropagatesUpstreamTruncation proves an
// explanation whose lists were capped upstream yields a partial, truncated
// packet even when every returned fact fits the page.
func TestBuildSupplyChainImpactPacketPropagatesUpstreamTruncation(t *testing.T) {
	t.Parallel()

	result := fiveFactSupplyChainResult()
	result.Truncated = true
	pkt, err := BuildSupplyChainImpactPacket(result, scPacketFreshTruth(), nil)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pkt.SourceFacts) != 5 {
		t.Fatalf("facts = %d, want all 5", len(pkt.SourceFacts))
	}
	assertPacketPartialTruncated(t, "upstream", pkt)
}
