// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainImpactPacketOperation names the log.Operation attribute on every
// stage event this route emits (query_timing.go).
const supplyChainImpactPacketOperation = "supply_chain_impact_packet_read"

// impactPacketReadFailedMessage is this route's fixed failure body (#7674); the
// response never carries err.Error().
const impactPacketReadFailedMessage = "supply-chain impact packet read failed"

const (
	supplyChainImpactPacketMaxSourceFactsLimit = 200
	supplyChainImpactPacketMaxOffset           = 10000
)

func validateImpactPacketPaging(r *http.Request) error {
	if raw := strings.TrimSpace(querycontract.QueryParam(r, "max_source_facts")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > supplyChainImpactPacketMaxSourceFactsLimit {
			return fmt.Errorf("max_source_facts must be an integer between 1 and %d", supplyChainImpactPacketMaxSourceFactsLimit)
		}
	}
	if raw := strings.TrimSpace(querycontract.QueryParam(r, "offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > supplyChainImpactPacketMaxOffset {
			return fmt.Errorf("offset must be an integer between 0 and %d", supplyChainImpactPacketMaxOffset)
		}
	}
	return nil
}

// ImpactPacketResponder composes and writes the portable
// investigation packet for a supply-chain impact explanation. Root package
// query implements it from the lane-B packet envelope
// (BuildSupplyChainImpactPacket, the refusal composer, and the packet
// writer); cmd wiring injects that implementation into
// Handler.PacketResponder.
//
// The seam exists because the packet envelope types live in root, which
// this package cannot import without a cycle through root's compatibility
// aliases. The hub passes only leaf values (the impact explanation body
// and the querycontract truth envelope); bounds still come from the live
// request inside root's implementation, exactly as before the move. If
// lane-B moves the envelope to an importable leaf, collapse this seam back
// to direct calls and delete the responder.
type ImpactPacketResponder interface {
	// RespondSupplyChainImpactPacket composes body and truth into the
	// portable packet (bounds from the request's max_source_facts, contract
	// defaults when absent) and writes it.
	RespondSupplyChainImpactPacket(
		w http.ResponseWriter,
		r *http.Request,
		body packet.ExplanationResult,
		truth *querycontract.TruthEnvelope,
	)
	// RespondSupplyChainImpactScopeRefusal writes the scope-not-found
	// refusal packet for a scoped caller whose subject resolved to no
	// granted repository.
	RespondSupplyChainImpactScopeRefusal(w http.ResponseWriter, r *http.Request)
}

func (h *Handler) getImpactPacket(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySupplyChainImpactExplanation,
		"GET /api/v0/investigations/supply-chain/impact/packet",
		ImpactExplanationCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ImpactExplanationCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"supply-chain impact packets require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ImpactExplanationCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactExplanationCapability),
		)
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	repositoryID, ok := h.resolveSupplyChainImpactRepositorySelector(w, r, querycontract.QueryParam(r, "repository_id"), access, ImpactExplanationCapability)
	if !ok {
		return
	}
	if h.PacketResponder == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"supply-chain impact packets require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ImpactExplanationCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactExplanationCapability),
		)
		return
	}
	if access.Scoped() && repositoryID == "" {
		h.PacketResponder.RespondSupplyChainImpactScopeRefusal(w, r)
		return
	}
	filter := impact.TrimExplanationFilter(packet.ExplanationFilter{
		FindingID:     querycontract.QueryParam(r, "finding_id"),
		AdvisoryID:    querycontract.QueryParam(r, "advisory_id"),
		CVEID:         querycontract.QueryParam(r, "cve_id"),
		PackageID:     querycontract.QueryParam(r, "package_id"),
		RepositoryID:  repositoryID,
		SubjectDigest: querycontract.QueryParam(r, "subject_digest"),
		ImageRef:      querycontract.QueryParam(r, "image_ref"),
		WorkloadID:    querycontract.QueryParam(r, "workload_id"),
		ServiceID:     querycontract.QueryParam(r, "service_id"),
	})
	if !filter.HasBoundedScope() {
		querycontract.WriteError(w, http.StatusBadRequest, "finding_id, or advisory_id/cve_id plus package_id, repository_id, subject_digest, image_ref, workload_id, or service_id is required")
		return
	}
	if err := validateImpactPacketPaging(r); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.ImpactExplanations == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"supply-chain impact packets require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ImpactExplanationCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactExplanationCapability),
		)
		return
	}

	explanationTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactPacketOperation, repositoryID, "impact_explanation_query")
	readCtx, routeObserver := impact.WithReadRouteObserver(r.Context())
	row, err := h.ImpactExplanations.ExplainSupplyChainImpact(readCtx, filter)
	if errors.Is(err, impact.ErrExplanationNotFound) {
		explanationTimer.Done(r.Context(), append(readRouteAttrs(routeObserver), slog.Bool("error", false))...)
		readiness := h.readSupplyChainImpactReadinessForScope(r, filter.ReadinessScope(), nil, false)
		body := impact.BuildNoEvidenceExplanation(filter, readiness)
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			ImpactExplanationCapability,
			querycontract.TruthBasisSemanticFacts,
			"no reducer-owned impact finding matched the bounded explanation scope; readiness explains missing evidence",
		)
		h.PacketResponder.RespondSupplyChainImpactPacket(w, r, body, truth)
		return
	}
	if errors.Is(err, impact.ErrExplanationAmbiguous) {
		explanationTimer.Done(r.Context(), append(readRouteAttrs(routeObserver), slog.Bool("error", false))...)
		readiness := h.readSupplyChainImpactReadinessForScope(r, filter.ReadinessScope(), nil, false)
		body := impact.BuildAmbiguousExplanation(
			filter,
			readiness,
			impact.ExplanationAmbiguousCandidateCount(err),
		)
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			ImpactExplanationCapability,
			querycontract.TruthBasisSemanticFacts,
			"bounded explanation scope matched multiple reducer-owned impact findings; provide finding_id or a narrower advisory/package/repository/image/workload/service scope",
		)
		h.PacketResponder.RespondSupplyChainImpactPacket(w, r, body, truth)
		return
	}
	explanationTimer.Done(r.Context(), append(readRouteAttrs(routeObserver), slog.Bool("error", err != nil))...)
	if errors.Is(err, impact.ErrFindingSupportsUnavailable) {
		h.writeImpactExplanationSupportsUnavailable(w, r)
		return
	}
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ImpactExplanationCapability) {
			return
		}
		writeStageFailure(w, r, explanationTimer, err, impactPacketReadFailedMessage)
		return
	}

	scope := impact.FindingReadinessScope(row.Finding, filter)
	findingResult := packet.FindingResult(row.Finding)
	readiness := h.readSupplyChainImpactReadinessForScope(r, scope, []packet.FindingResult{findingResult}, false)
	body := impact.BuildExplanation(filter, row, readiness)
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		ImpactExplanationCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from one reducer-owned impact finding and its bounded evidence fact ids; reachability and deployment anchors are reported only when evidence exists",
	)
	h.PacketResponder.RespondSupplyChainImpactPacket(w, r, body, truth)
}
