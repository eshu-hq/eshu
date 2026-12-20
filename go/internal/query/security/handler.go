// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	querycloudtrail "github.com/eshu-hq/eshu/go/internal/query/security/cloudtrail"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

var queryHandlerTracer = tracing.HandlerTracer()

// Handler serves security posture and cross-domain CVE correlation HTTP endpoints.
type Handler struct {
	Neo4j                    querycontract.GraphQuery
	Content                  querycontract.ContentStore
	AdvisoryEvidence         advisory.EvidenceStore
	ImpactFindings           impact.FindingStore
	ImpactAggregates         impact.AggregateStore
	SecurityAlerts           supplychain.SecurityAlertReconciliationStore
	SecurityAlertAggregates  supplychain.SecurityAlertReconciliationAggregateStore
	ContainerImageIdentities supplychain.ContainerImageIdentityStore
	ContainerImageAggregates supplychain.ContainerImageIdentityAggregateStore
	SBOMAttachments          supplychain.SBOMAttestationAttachmentStore
	SBOMAttachmentAggregates supplychain.SBOMAttestationAttachmentAggregateStore
	CollectorReadiness       CollectorReadinessSummaryStore
	FindingsCoverage         FindingsCoverageStore
	CloudTrailActivity       querycloudtrail.Store
	// PostureTimeout is the total read budget for one posture fan-out. Zero
	// or a value outside [MinPostureTimeout, MaxPostureTimeout] uses
	// DefaultPostureTimeout; wire it with ResolvePostureTimeout.
	PostureTimeout time.Duration
	Profile        querycontract.QueryProfile
	Instruments    *telemetry.Instruments
	Logger         *slog.Logger
}

// Mount registers security posture routes on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/security/toxic-combinations", h.listToxicCombinations)
	mux.HandleFunc("GET /api/v0/security/findings", h.listCloudSecurityFindings)
	mux.HandleFunc("GET /api/v0/security/findings/summary", h.summarizeCloudSecurityFindings)
	mux.HandleFunc("GET /api/v0/security/findings/coverage", h.getCloudSecurityFindingsCoverage)
	mux.HandleFunc("GET /api/v0/security/cve/{cve_id}/correlation", h.correlateCVE)
	mux.HandleFunc("GET /api/v0/security/posture", h.getSecurityPosture)
	mux.HandleFunc("GET /api/v0/security/remediation/top-actions", h.getTopRemediationActions)
	mux.HandleFunc("GET /api/v0/security/remediation/resources", h.listRemediationResources)
	mux.HandleFunc("GET /api/v0/security/network/security-groups", h.listSecurityGroups)
	mux.HandleFunc("GET /api/v0/cloud/security-groups/rules", h.listSecurityGroupRules)
	mux.HandleFunc("GET /api/v0/security/edge/cloudflare", h.listCloudflareEdge)
	mux.HandleFunc("GET /api/v0/security/cloudtrail/activity", h.listCloudTrailActivity)
}

func (h *Handler) listCloudTrailActivity(w http.ResponseWriter, r *http.Request) {
	var (
		store  querycloudtrail.Store
		logger *slog.Logger
	)
	if h != nil {
		store = h.CloudTrailActivity
		logger = h.Logger
	}
	querycloudtrail.HandleList(w, r, querycloudtrail.Deps{
		Store:   store,
		Profile: h.profile(),
		Logger:  logger,
	})
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

func (h *Handler) listToxicCombinations(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQueryToxicCombinations,
		routeToxicCombinations,
		CapabilityToxicCombinationsList,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordQueryDuration(r.Context(), start, outcome)
		recordQueryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityToxicCombinationsList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"toxic combinations requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilityToxicCombinationsList,
			h.profile(),
			querycontract.RequiredProfile(CapabilityToxicCombinationsList),
		)
		return
	}

	pq, err := parseQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordQueryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := ListResponse{
			Findings:   []Finding{},
			Count:      0,
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Truncated:  false,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilityToxicCombinationsList,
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

	var (
		findings      []Finding
		truncated     bool
		exactTotal    int
		hasExactTotal bool
		minTotal      int
	)

	if pq.Filters.GroupByHost {
		cypher, params := buildToxicCombinationsHostGroupQuery(access, pq)
		rows, err := h.Neo4j.Run(r.Context(), cypher, params)
		if err != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, err, CapabilityToxicCombinationsList) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "toxic combinations query failed")
			return
		}
		hitFetchCap := len(rows) >= maxToxicGroupFetchLimit
		var matchedTotal int
		findings, truncated, matchedTotal = mergeToxicFindingsByHost(rows, pq.Offset, pq.Limit, hitFetchCap)
		if !hitFetchCap {
			exactTotal = matchedTotal
			hasExactTotal = true
		} else {
			minTotal = matchedTotal
		}
	} else {
		cypher, params := buildToxicCombinationsQuery(access, pq)
		rows, err := h.Neo4j.Run(r.Context(), cypher, params)
		if err != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, err, CapabilityToxicCombinationsList) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "toxic combinations query failed")
			return
		}

		if len(rows) > pq.Limit {
			truncated = true
			rows = rows[:pq.Limit]
		}

		if !truncated && (pq.Offset == 0 || len(rows) > 0) {
			exactTotal = pq.Offset + len(rows)
			hasExactTotal = true
		} else {
			countCypher, countParams := buildToxicCombinationsCountQuery(access, pq)
			countRows, err := h.Neo4j.Run(r.Context(), countCypher, countParams)
			if err != nil {
				h.recordPaginationCountError(r.Context(), routeToxicCombinations, "toxic_combinations_count", err)
				if len(rows) > 0 {
					minTotal = pq.Offset + len(rows)
				}
			} else {
				exactTotal, hasExactTotal = extractCypherCount(countRows)
				if !hasExactTotal && len(rows) > 0 {
					minTotal = pq.Offset + len(rows)
				}
			}
		}

		findings = make([]Finding, 0, len(rows))
		for _, row := range rows {
			findings = append(findings, decodeFindingRow(row))
		}
	}

	h.hydrateToxicHostMetadata(r.Context(), access, findings)
	h.respondToxicCombinations(w, r, start, span, access, pq, findings, truncated, exactTotal, hasExactTotal, minTotal)
}

func (h *Handler) recordPaginationCountError(ctx context.Context, route, stage string, err error) {
	trace.SpanFromContext(ctx).RecordError(err)
	if h != nil && h.Logger != nil {
		h.Logger.WarnContext(ctx, "pagination count query failed; degrading to lower_bound",
			"route", route,
			"stage", stage,
			"pagination_fallback", string(pagination.AccuracyLowerBound),
			"error", truncateText(err.Error(), 256),
		)
	}
}

func (h *Handler) respondToxicCombinations(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	span interface{ SetAttributes(...attribute.KeyValue) },
	access querycontract.RepositoryAccessFilter,
	pq parsedQuery,
	findings []Finding,
	truncated bool,
	exactTotal int,
	hasExactTotal bool,
	minTotal int,
) {
	if findings == nil {
		findings = []Finding{}
	}

	var paginationMeta pagination.Metadata
	if hasExactTotal {
		paginationMeta = pagination.OffsetExact(len(findings), pq.Limit, pq.Offset, exactTotal, truncated, "")
	} else {
		paginationMeta = pagination.OffsetLowerBound(len(findings), pq.Limit, pq.Offset, truncated, "").WithMinTotalCount(minTotal)
	}

	resp := ListResponse{
		Findings:   findings,
		Count:      len(findings),
		Limit:      pq.Limit,
		Offset:     pq.Offset,
		Truncated:  truncated,
		Pagination: paginationMeta,
		Filters:    pq.Filters,
		Scoped:     access.Scoped(),
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilityToxicCombinationsList,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized ToxicCombinationFinding nodes in Neo4j",
	)
	resp, truth = fitResponseBudget(resp, truth)

	recordQueryDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Bool("eshu.truncated", resp.Truncated),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served toxic combinations list",
			"count", resp.Count,
			"truncated", resp.Truncated,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func fitResponseBudget(resp ListResponse, truth *querycontract.TruthEnvelope) (ListResponse, *querycontract.TruthEnvelope) {
	if resp.Pagination.Mode == "" {
		resp.Pagination = pagination.OffsetLowerBound(resp.Count, resp.Limit, resp.Offset, resp.Truncated, "")
	}
	wasExact := resp.Pagination.TotalCountAccuracy == pagination.AccuracyExact
	knownTotal := resp.Pagination.TotalCount
	if truth != nil {
		truth.Omissions = buildOmissionsFromFindings(resp.Findings)
	}
	for len(resp.Findings) > 1 && estimatedEnvelopeBytes(resp, truth) >= MaxResponseBytes-2048 {
		resp.Findings = resp.Findings[:len(resp.Findings)-1]
		resp.Count = len(resp.Findings)
		resp.Truncated = true
		if wasExact {
			resp.Pagination = pagination.OffsetExact(resp.Count, resp.Limit, resp.Offset, knownTotal, true, "")
		} else {
			resp.Pagination = pagination.OffsetLowerBound(resp.Count, resp.Limit, resp.Offset, true, "").WithMinTotalCount(knownTotal)
		}
		if truth != nil {
			truth.Omissions = buildOmissionsFromFindings(resp.Findings)
		}
	}
	return resp, truth
}

func estimatedEnvelopeBytes(resp ListResponse, truth *querycontract.TruthEnvelope) int {
	b, err := json.Marshal(querycontract.ResponseEnvelope{Data: resp, Truth: truth})
	if err != nil {
		return 0
	}
	return len(b)
}
