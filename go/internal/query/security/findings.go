// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) listCloudSecurityFindings(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityFindings,
		routeSecurityFindings,
		CapabilitySecurityFindingsList,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordFindingsDuration(r.Context(), start, outcome)
		recordFindingsError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityFindingsList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cloud security findings query requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityFindingsList,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityFindingsList),
		)
		return
	}

	pq, err := parseFindingsQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordFindingsDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SecurityFindingsResponse{
			Findings:  []CloudSecurityFindingItem{},
			Count:     0,
			Limit:     pq.Limit,
			Offset:    pq.Offset,
			Truncated: false,
			Filters:   pq.Filters,
			Scoped:    true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityFindingsList,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	cypher, params := buildCloudSecurityFindingsQuery(access, pq)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityFindingsList) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "cloud security findings query failed")
		return
	}

	truncated := false
	if len(rows) > pq.Limit {
		truncated = true
		rows = rows[:pq.Limit]
	}

	findings := make([]CloudSecurityFindingItem, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, decodeCloudSecurityFindingRow(row))
	}

	resp := SecurityFindingsResponse{
		Findings:  findings,
		Count:     len(findings),
		Limit:     pq.Limit,
		Offset:    pq.Offset,
		Truncated: truncated,
		Filters:   pq.Filters,
		Scoped:    access.Scoped(),
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityFindingsList,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized CloudSecurityFinding nodes in Neo4j",
	)
	resp, truth = fitFindingsResponseBudget(resp, truth)

	recordFindingsDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Bool("eshu.truncated", resp.Truncated),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served cloud security findings list",
			"count", resp.Count,
			"truncated", resp.Truncated,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func fitFindingsResponseBudget(
	resp SecurityFindingsResponse,
	truth *querycontract.TruthEnvelope,
) (SecurityFindingsResponse, *querycontract.TruthEnvelope) {
	syncTruth := func() {
		truth.Truncated = resp.Truncated
		truth.Omissions = buildCloudSecurityFindingsOmissions(resp)
	}
	syncTruth()
	if estimatedFindingsEnvelopeBytes(resp, truth) < MaxResponseBytes {
		return resp, truth
	}
	resp.Truncated = true
	for len(resp.Findings) > 0 && estimatedFindingsEnvelopeBytes(resp, truth) >= MaxResponseBytes {
		resp.Findings = resp.Findings[:len(resp.Findings)-1]
		resp.Count = len(resp.Findings)
		syncTruth()
	}
	return resp, truth
}

func buildCloudSecurityFindingsOmissions(resp SecurityFindingsResponse) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if len(resp.Findings) == 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  "NOT_OBSERVED: no cloud security findings observed for query filters (collector absent or zero matching findings)",
			Total:   0,
		})
	}
	if resp.Truncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  "cloud security findings truncated to bounded page limit or 256 KiB response budget",
			Total:   resp.Count,
		})
	}
	return omissions
}

func estimatedFindingsEnvelopeBytes(resp SecurityFindingsResponse, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(struct {
		Data  SecurityFindingsResponse     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth,omitempty"`
	}{
		Data:  resp,
		Truth: truth,
	})
	if err != nil {
		return MaxResponseBytes
	}
	return len(b)
}
