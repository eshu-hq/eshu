// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const driftPacketMaxOffset = 10000

// Fixed bodies of the failure steps on GET /api/v0/investigations/drift/packet
// (#7674): the drift finding readback, the packet build, and the
// scope-not-found refusal packet build. No error text reaches the body; each
// error goes on the request span.
const (
	driftPacketReadFailedMessage    = "drift packet readback failed"
	driftPacketBuildFailedMessage   = "drift packet build failed"
	driftRefusalPacketFailedMessage = "drift refusal packet build failed"
)

type driftInvestigationPacketResponse struct {
	packet.InvestigationEvidencePacket
	Count      int                 `json:"count"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	Truncated  bool                `json:"truncated"`
	NextOffset *int                `json:"next_offset,omitempty"`
	Pagination pagination.Metadata `json:"pagination"`
}

func parseDriftPacketPagination(r *http.Request) (int, int, error) {
	limit := cloudRuntimeDriftMaxLimit
	if raw := strings.TrimSpace(QueryParam(r, "limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > cloudRuntimeDriftMaxLimit {
			return 0, 0, fmt.Errorf("limit must be between 1 and %d", cloudRuntimeDriftMaxLimit)
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(QueryParam(r, "offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > driftPacketMaxOffset {
			return 0, 0, fmt.Errorf("offset must be between 0 and %d", driftPacketMaxOffset)
		}
		offset = parsed
	}
	return limit, offset, nil
}

func (h *CloudRuntimeDriftHandler) getDriftPacket(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudRuntimeDriftFindings,
		"GET /api/v0/investigations/drift/packet",
		cloudRuntimeDriftReadbackCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), cloudRuntimeDriftReadbackCapability) {
		h.writeContractError(
			w, r,
			http.StatusNotImplemented,
			"drift packets require reducer-materialized provider-neutral drift facts",
			ErrorCodeUnsupportedCapability,
		)
		return
	}
	limit, offset, err := parseDriftPacketPagination(r)
	if err != nil {
		h.writeContractError(w, r, http.StatusBadRequest, err.Error(), ErrorCodeInvalidArgument)
		return
	}
	req := cloudRuntimeDriftRequest{
		ScopeID:          QueryParam(r, "scope_id"),
		AccountID:        QueryParam(r, "account_id"),
		ProjectID:        QueryParam(r, "project_id"),
		SubscriptionID:   QueryParam(r, "subscription_id"),
		Provider:         QueryParam(r, "provider"),
		CloudResourceUID: QueryParam(r, "cloud_resource_uid"),
		Limit:            limit,
		Offset:           offset,
	}
	filter, err := normalizeCloudRuntimeDriftRequest(req)
	if err != nil {
		h.writeContractError(w, r, http.StatusBadRequest, err.Error(), ErrorCodeInvalidArgument)
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Scoped() && !access.AllowsDirectScopeID(filter.ScopeID) {
		pkt, err := refusalPacketForAPI(packet.InvestigationFamilyDrift, packet.PacketRefusalScopeNotFound)
		if err != nil {
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, driftRefusalPacketFailedMessage)
			return
		}
		WriteSuccess(w, r, http.StatusOK, driftInvestigationPacketResponse{
			InvestigationEvidencePacket: pkt,
			Count:                       0,
			Limit:                       filter.Limit,
			Offset:                      filter.Offset,
			Truncated:                   false,
			Pagination:                  pagination.OffsetExact(0, filter.Limit, filter.Offset, 0, false, ""),
		}, pkt.Truth)
		return
	}
	if h == nil || h.Store == nil {
		h.writeContractError(
			w, r,
			http.StatusNotImplemented,
			"drift packets require the reducer drift finding read model",
			ErrorCodeReadModelUnavailable,
		)
		return
	}
	total, err := h.Store.CountActiveMultiCloudRuntimeDriftFindings(r.Context(), filter)
	if err != nil {
		h.writeReadbackFailure(w, r, err, driftPacketReadFailedMessage)
		return
	}
	rows, err := h.Store.ListActiveMultiCloudRuntimeDriftFindings(r.Context(), filter)
	if err != nil {
		h.writeReadbackFailure(w, r, err, driftPacketReadFailedMessage)
		return
	}
	truth := BuildTruthEnvelope(
		h.profile(),
		cloudRuntimeDriftReadbackCapability,
		TruthBasisSemanticFacts,
		"resolved from active reducer-materialized provider-neutral runtime drift findings (reducer_multi_cloud_runtime_drift_finding)",
	)
	subject := map[string]string{"scope_id": filter.ScopeID}
	packet.AddSubjectKey(subject, "provider", filter.Provider)
	packet.AddSubjectKey(subject, "cloud_resource_uid", filter.CloudResourceUID)
	views := cloudRuntimeDriftFindingViews(rows)
	pkt, err := packet.BuildDriftPacket(views, subject, truth, packetBoundsFromRequest(r))
	if err != nil {
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, driftPacketBuildFailedMessage)
		return
	}
	truncated := cloudRuntimeDriftTruncated(filter.Offset, len(views), total)
	pageMeta := pagination.OffsetExact(len(views), filter.Limit, filter.Offset, total, truncated, "")
	var nextOffset *int
	if truncated && len(views) > 0 && filter.Offset+len(views) <= driftPacketMaxOffset {
		next := filter.Offset + len(views)
		nextOffset = &next
	} else {
		pageMeta.NextArgs = nil
	}
	WriteSuccess(w, r, http.StatusOK, driftInvestigationPacketResponse{
		InvestigationEvidencePacket: pkt,
		Count:                       len(views),
		Limit:                       filter.Limit,
		Offset:                      filter.Offset,
		Truncated:                   truncated,
		NextOffset:                  nextOffset,
		Pagination:                  pageMeta,
	}, pkt.Truth)
}
