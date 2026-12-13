// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// fiveFactImpactExplanation is a resolved explanation with five evidence
// facts, enough for a two-fact page to leave facts on both sides.
func fiveFactImpactExplanation() packet.ExplanationResult {
	body := packet.ExplanationResult{
		Outcome:   "finding_explained",
		Input:     packet.ExplanationFilter{FindingID: "finding-1"},
		Finding:   &packet.FindingResult{FindingID: "finding-1", Status: "affected"},
		Path:      []packet.PathHop{{Hop: "advisory", Status: "present"}},
		Readiness: packet.ReadinessEnvelope{State: packet.ReadinessStateReadyWithFindings},
		Freshness: packet.ExplanationFreshness{State: "fresh", LatestObservedAt: "2026-06-18T00:00:00Z"},
	}
	for i := 0; i < 5; i++ {
		body.Evidence = append(body.Evidence, packet.EvidenceFactSummary{
			FactID: fmt.Sprintf("fact-%d", i), FactKind: "vulnerability_advisory", SourceSystem: "osv",
		})
	}
	return body
}

func respondImpactPacket(t *testing.T, body packet.ExplanationResult, query string) packet.InvestigationEvidencePacket {
	t.Helper()
	truth := &querycontract.TruthEnvelope{
		Level:     querycontract.TruthLevelExact,
		Profile:   querycontract.ProfileLocalAuthoritative,
		Basis:     querycontract.TruthBasisAuthoritativeGraph,
		Freshness: querycontract.TruthFreshness{State: querycontract.FreshnessFresh},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v0/investigations/supply-chain/impact/packet?"+query, nil)
	supplyChainImpactPacketResponder{}.RespondSupplyChainImpactPacket(rec, req, body, truth)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status = %d body = %s", query, rec.Code, rec.Body.String())
	}
	var pkt packet.InvestigationEvidencePacket
	if err := json.Unmarshal(rec.Body.Bytes(), &pkt); err != nil {
		t.Fatalf("%s: decode: %v", query, err)
	}
	if pkt.Pagination == nil {
		t.Fatalf("%s: pagination missing", query)
	}
	return pkt
}

func assertImpactPacketPartial(t *testing.T, name string, pkt packet.InvestigationEvidencePacket) {
	t.Helper()
	if !pkt.Bounds.Truncated || !slices.Contains(pkt.Bounds.TruncatedLayers, "source_facts") {
		t.Errorf("%s: bounds = %#v, want truncated source_facts", name, pkt.Bounds)
	}
	if !pkt.Answer.Partial || !slices.Contains(pkt.Answer.UnsupportedReasons, "packet truncated; not all evidence is included") {
		t.Errorf("%s: answer = %#v, want partial with packet truncated", name, pkt.Answer)
	}
}

// TestSupplyChainImpactPacketPagesInsideBuilder proves each served page
// derives its packet_id, truncation, and answer from the page it returns.
func TestSupplyChainImpactPacketPagesInsideBuilder(t *testing.T) {
	t.Parallel()

	body := fiveFactImpactExplanation()
	first := respondImpactPacket(t, body, "finding_id=finding-1&max_source_facts=2&offset=0")
	second := respondImpactPacket(t, body, "finding_id=finding-1&max_source_facts=2&offset=2")

	if first.PacketID == second.PacketID {
		t.Fatalf("pages share packet_id %q", first.PacketID)
	}
	assertImpactPacketPartial(t, "offset=0", first)
	assertImpactPacketPartial(t, "offset=2", second)
	if second.SourceFacts[0].FactID != "fact-2" || len(second.SourceFacts) != 2 {
		t.Fatalf("offset=2 facts = %#v, want fact-2, fact-3", second.SourceFacts)
	}
	pg := second.Pagination
	if pg.Returned != 2 || pg.TotalCount != 5 || pg.TotalCountAccuracy != "exact" || !pg.HasMore ||
		pg.NextArgs["offset"] != float64(4) || pg.CurrentPage != 2 || pg.TotalPages != 3 {
		t.Fatalf("offset=2 pagination = %#v, want 2 of 5 exact, next offset 4", pg)
	}
	last := respondImpactPacket(t, body, "finding_id=finding-1&max_source_facts=2&offset=4")
	if last.Pagination.HasMore || last.Pagination.NextArgs != nil || last.Pagination.Returned != 1 {
		t.Fatalf("last page pagination = %#v, want final page", last.Pagination)
	}
}

// TestSupplyChainImpactPacketUpstreamTruncationIsLowerBound proves an
// explanation capped upstream yields a partial packet whose total is a lower
// bound, and that a past-end page never claims has_more without next_args.
func TestSupplyChainImpactPacketUpstreamTruncationIsLowerBound(t *testing.T) {
	t.Parallel()

	body := fiveFactImpactExplanation()
	body.Truncated = true
	pkt := respondImpactPacket(t, body, "finding_id=finding-1")
	assertImpactPacketPartial(t, "upstream", pkt)
	if got := pkt.Pagination.TotalCountAccuracy; got != "lower_bound" {
		t.Fatalf("total_count_accuracy = %q, want lower_bound", got)
	}
	if pkt.Pagination.TotalCount != 5 {
		t.Fatalf("total_count = %d, want 5", pkt.Pagination.TotalCount)
	}

	past := respondImpactPacket(t, body, "finding_id=finding-1&offset=50")
	if past.Pagination.HasMore && past.Pagination.NextArgs == nil {
		t.Fatalf("past-end page = %#v, has_more without next_args", past.Pagination)
	}
	if past.Pagination.TotalCountAccuracy != "lower_bound" {
		t.Fatalf("past-end accuracy = %q, want lower_bound", past.Pagination.TotalCountAccuracy)
	}
}
