// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/query/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	supplyChainImpactPacketDefaultMaxSourceFacts = 200
	supplyChainImpactPacketMaxOffset             = 10000
)

func supplyChainImpactPacketPaging(r *http.Request) (int, int) {
	limit := QueryParamInt(r, "max_source_facts", supplyChainImpactPacketDefaultMaxSourceFacts)
	if limit <= 0 || limit > supplyChainImpactPacketDefaultMaxSourceFacts {
		limit = supplyChainImpactPacketDefaultMaxSourceFacts
	}
	offset := QueryParamInt(r, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	if offset > supplyChainImpactPacketMaxOffset {
		offset = supplyChainImpactPacketMaxOffset
	}
	return limit, offset
}

func packetPaginationFromMetadata(pg pagination.Metadata) *packet.PacketPagination {
	return &packet.PacketPagination{
		Mode:                string(pg.Mode),
		Returned:            pg.Returned,
		Limit:               pg.Limit,
		TotalCount:          pg.TotalCount,
		TotalCountAccuracy:  string(pg.TotalCountAccuracy),
		TotalPages:          pg.TotalPages,
		CurrentPage:         pg.CurrentPage,
		HasMore:             pg.HasMore,
		NextArgs:            pg.NextArgs,
		SuggestedRollupTool: pg.SuggestedRollupTool,
	}
}

func packetBoundsFromRequest(r *http.Request) *packet.PacketBounds {
	maxSourceFacts := QueryParamInt(r, "max_source_facts", 0)
	if maxSourceFacts <= 0 {
		return nil
	}
	return &packet.PacketBounds{MaxSourceFacts: maxSourceFacts}
}

func writeInvestigationPacket(
	w http.ResponseWriter,
	r *http.Request,
	pkt packet.InvestigationEvidencePacket,
) {
	WriteSuccess(w, r, http.StatusOK, pkt, pkt.Truth)
}

func refusalPacketForAPI(
	family packet.InvestigationFamily,
	refusal packet.PacketRefusalState,
) (packet.InvestigationEvidencePacket, error) {
	return packet.NewInvestigationEvidencePacket(packet.InvestigationPacketInput{
		Family:  family,
		Subject: map[string]string{"scope": "unavailable"},
		Refusal: refusal,
	})
}

// === Lane-B packet responder (formerly chain_impact_packet_responder.go) ===

// Fixed bodies of the two packet build steps behind GET
// /api/v0/investigations/supply-chain/impact/packet (#7674). Neither builds
// from a read: a build error quotes packet contents, so it goes on the request
// span, never into the body.
const (
	supplyChainImpactPacketBuildFailedMessage   = "supply-chain impact packet build failed"
	supplyChainImpactRefusalPacketFailedMessage = "supply-chain impact refusal packet build failed"
)

// supplyChainImpactPacketResponder implements
// supplychain.ImpactPacketResponder from the lane-B packet
// envelope. It lives in root because the envelope types
// (packet.InvestigationEvidencePacket, packet.PacketBounds, the refusal
// composer) now live in the packet leaf; this responder stays in root so cmd
// wiring and the supply-chain hub keep their seam unchanged. the hub passes only leaf values and the live request, so bounds
// still come from packetBoundsFromRequest on the same request the route
// received — byte-identical to the pre-move route.
//
// The envelope moved to the packet leaf (#9669 row 3); the hub keeps
// calling through this responder so its seam and cmd wiring stay unchanged.
type supplyChainImpactPacketResponder struct{}

// NewSupplyChainImpactPacketResponder builds the lane-B packet responder
// cmd wiring injects into the supply-chain hub handler.
func NewSupplyChainImpactPacketResponder() supplychain.ImpactPacketResponder {
	return supplyChainImpactPacketResponder{}
}

// RespondSupplyChainImpactPacket composes body and truth into the portable
// packet, applies source-facts offset/max_source_facts paging with canonical
// pagination metadata, and writes it.
func (supplyChainImpactPacketResponder) RespondSupplyChainImpactPacket(
	w http.ResponseWriter,
	r *http.Request,
	body packet.ExplanationResult,
	truth *querycontract.TruthEnvelope,
) {
	limit, offset := supplyChainImpactPacketPaging(r)
	pkt, err := packet.BuildSupplyChainImpactPacket(body, truth, nil)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, supplyChainImpactPacketBuildFailedMessage)
		return
	}
	allFacts := pkt.SourceFacts
	totalFacts := len(allFacts)
	capTruncated := slices.Contains(pkt.Bounds.TruncatedLayers, "source_facts")

	pageFacts := []packet.PacketSourceFact{}
	if offset < totalFacts {
		end := offset + limit
		if end > totalFacts {
			end = totalFacts
		}
		pageFacts = allFacts[offset:end]
	}
	pkt.SourceFacts = pageFacts
	pkt.Bounds.MaxSourceFacts = limit
	if offset+len(pageFacts) < totalFacts {
		pkt.Bounds.Truncated = true
		if !slices.Contains(pkt.Bounds.TruncatedLayers, "source_facts") {
			pkt.Bounds.TruncatedLayers = append(pkt.Bounds.TruncatedLayers, "source_facts")
		}
	}

	hasMore := offset+len(pageFacts) < totalFacts || capTruncated
	var pg pagination.Metadata
	if capTruncated {
		pg = pagination.OffsetLowerBound(len(pageFacts), limit, offset, hasMore, "").WithMinTotalCount(totalFacts)
	} else {
		pg = pagination.OffsetExact(len(pageFacts), limit, offset, totalFacts, hasMore, "")
	}
	pkt.Pagination = packetPaginationFromMetadata(pg)
	writeInvestigationPacket(w, r, pkt)
}

// RespondSupplyChainImpactScopeRefusal writes the scope-not-found refusal
// packet, carrying canonical empty pagination metadata.
func (supplyChainImpactPacketResponder) RespondSupplyChainImpactScopeRefusal(
	w http.ResponseWriter,
	r *http.Request,
) {
	limit, offset := supplyChainImpactPacketPaging(r)
	pkt, err := refusalPacketForAPI(packet.InvestigationFamilySupplyChainImpact, packet.PacketRefusalScopeNotFound)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, supplyChainImpactRefusalPacketFailedMessage)
		return
	}
	pkt.Pagination = packetPaginationFromMetadata(pagination.OffsetExact(0, limit, offset, 0, false, ""))
	writeInvestigationPacket(w, r, pkt)
}

// Fixed bodies of the packet-build failure steps on GET
// /api/v0/investigations/deployable-unit/packet (#7674): the packet build
// and the scope-not-found refusal packet build. A build error quotes packet
// contents, so it goes on the request span, never into the body.
const (
	deployableUnitPacketBuildFailedMessage   = "deployable-unit packet build failed"
	deployableUnitRefusalPacketFailedMessage = "deployable-unit refusal packet build failed"
)

// deployableUnitPacketResponder implements
// evidence.DeployableUnitPacketResponder from the packet leaf envelope. It
// lives in root because cmd wiring and the evidence handler keep their seam; the evidence handler passes
// only leaf values and the live request, so bounds still come from
// packetBoundsFromRequest on the same request the route received —
// byte-identical to the pre-move route.
//
// The envelope moved to the packet leaf (#9669 row 3); the evidence handler
// keeps calling through this responder so its seam and cmd wiring stay unchanged.
type deployableUnitPacketResponder struct{}

// NewDeployableUnitPacketResponder builds the lane-B packet responder cmd
// wiring injects into the evidence handler.
func NewDeployableUnitPacketResponder() evidence.DeployableUnitPacketResponder {
	return deployableUnitPacketResponder{}
}

// RespondDeployableUnitPacket composes decisions and subject into the
// portable packet and writes it, exactly as the pre-move
// getDeployableUnitPacket did.
func (deployableUnitPacketResponder) RespondDeployableUnitPacket(
	w http.ResponseWriter,
	r *http.Request,
	decisions []packet.AdmissionDecisionResult,
	subject map[string]string,
	truth *querycontract.TruthEnvelope,
) {
	pkt, err := packet.BuildDeployableUnitPacket(decisions, subject, truth, packetBoundsFromRequest(r))
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, deployableUnitPacketBuildFailedMessage)
		return
	}
	writeInvestigationPacket(w, r, pkt)
}

func (deployableUnitPacketResponder) RespondDeployableUnitPacketPage(
	w http.ResponseWriter,
	r *http.Request,
	decisions []packet.AdmissionDecisionResult,
	subject map[string]string,
	truth *querycontract.TruthEnvelope,
	pg pagination.Metadata,
) {
	pkt, err := packet.BuildDeployableUnitPacket(decisions, subject, truth, packetBoundsFromRequest(r))
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, deployableUnitPacketBuildFailedMessage)
		return
	}
	pkt.Pagination = packetPaginationFromMetadata(pg)
	writeInvestigationPacket(w, r, pkt)
}

// RespondDeployableUnitScopeRefusal writes the scope-not-found refusal
// packet, exactly as the pre-move getDeployableUnitPacket did.
func (deployableUnitPacketResponder) RespondDeployableUnitScopeRefusal(
	w http.ResponseWriter,
	r *http.Request,
) {
	pkt, err := refusalPacketForAPI(packet.InvestigationFamilyDeployableUnit, packet.PacketRefusalScopeNotFound)
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, deployableUnitRefusalPacketFailedMessage)
		return
	}
	writeInvestigationPacket(w, r, pkt)
}
