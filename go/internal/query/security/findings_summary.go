// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/fields"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) summarizeCloudSecurityFindings(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityFindingsSummary,
		routeSecurityFindingsSummary,
		CapabilitySecurityFindingsSummary,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordFindingsSummaryDuration(r.Context(), start, outcome)
		recordFindingsSummaryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityFindingsSummary) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"cloud security findings summary requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityFindingsSummary,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityFindingsSummary),
		)
		return
	}

	pq, err := parseFindingsSummaryQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordFindingsSummaryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SecurityFindingsSummaryResponse{
			GroupBy:       string(pq.GroupBy),
			TotalFindings: 0,
			Groups:        []SecurityFindingsSummaryGroup{},
			Count:         0,
			Limit:         pq.Limit,
			Offset:        pq.Offset,
			NextOffset:    nil,
			Totals:        SecurityFindingsSummaryTotals{},
			Truncated:     false,
			Pagination:    pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:       pq.Filters,
			Scoped:        true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityFindingsSummary,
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

	agg, timeGuardCapped, err := h.fetchCloudSecurityFindingsSummary(r.Context(), access, pq)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityFindingsSummary) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "cloud security findings summary query failed")
		return
	}
	if pq.GroupBy == summaryGroupByAccountID && len(agg.Groups) > 0 {
		acctIDs := make([]string, 0, len(agg.Groups))
		for _, g := range agg.Groups {
			acctIDs = append(acctIDs, g.Key)
		}
		if names := h.hydrateAccountNames(r.Context(), access, routeSecurityFindingsSummary, acctIDs); len(names) > 0 {
			for i := range agg.Groups {
				if name := names[agg.Groups[i].Key]; name != "" {
					agg.Groups[i].AccountName = name
				}
			}
		}
	}
	resp := buildFindingsSummaryResponse(pq, agg, access)

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityFindingsSummary,
		querycontract.TruthBasisAuthoritativeGraph,
		"aggregated in Neo4j from materialized CloudSecurityFinding nodes",
	)
	coverage, coverageErr := h.readFindingsCoverage(r.Context(), access, pq.Filters, routeSecurityFindingsSummary)
	coverageOmissions := applyFindingsCoverageTruth(truth, coverage, coverageErr)
	if timeGuardCapped {
		coverageOmissions = append(coverageOmissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  fmt.Sprintf("time-filtered summary evaluation was bounded to %d candidate rows; narrow filters for complete coverage", maxTimeSummaryFetchLimit),
			Total:   maxTimeSummaryFetchLimit,
		})
	}
	enforceSummaryByteBudget(&resp, truth, &agg, fieldsSetForBudget(r), coverageOmissions)

	recordFindingsSummaryDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.String("eshu.group_by", string(pq.GroupBy)),
		attribute.Int("eshu.group_count", len(resp.Groups)),
		attribute.Int("eshu.total_findings", resp.TotalFindings),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served cloud security findings summary",
			"group_by", string(pq.GroupBy),
			"groups", len(resp.Groups),
			"total_findings", resp.TotalFindings,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func (h *Handler) fetchCloudSecurityFindingsSummary(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	pq parsedFindingsSummaryQuery,
) (decodedSummaryAggregate, bool, error) {
	if pq.Filters.hasTimeFilter() {
		return h.fetchTimeGuardedSummary(ctx, access, pq)
	}
	totalsCypher, totalsParams := buildCloudSecurityFindingsSummaryTotalsQuery(access, pq)
	totalsRow, err := h.Neo4j.RunSingle(ctx, totalsCypher, totalsParams)
	if err != nil {
		return decodedSummaryAggregate{}, false, fmt.Errorf("summary totals query: %w", err)
	}
	totals := decodeSummaryTotals(totalsRow)
	var groupRows []map[string]any
	if totals.TotalFindings > 0 {
		cypher, params := buildCloudSecurityFindingsSummaryQuery(access, pq)
		groupRows, err = h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return decodedSummaryAggregate{}, false, fmt.Errorf("summary groups query: %w", err)
		}
	}
	return decodeSummaryRows(totals, groupRows, pq.Limit, pq.Offset), false, nil
}

func buildFindingsSummaryResponse(
	pq parsedFindingsSummaryQuery,
	agg decodedSummaryAggregate,
	access querycontract.RepositoryAccessFilter,
) SecurityFindingsSummaryResponse {
	nextOff := nextSecurityOffset(pq.Offset, len(agg.Groups), agg.Truncated, MaxFindingsSummaryOffset)
	pg := pagination.OffsetExact(len(agg.Groups), pq.Limit, pq.Offset, agg.TotalGroups, agg.Truncated, "")
	if nextOff == nil {
		pg.NextArgs = nil
	}
	return SecurityFindingsSummaryResponse{
		GroupBy:       string(pq.GroupBy),
		TotalFindings: agg.TotalFindings,
		Groups:        agg.Groups,
		Count:         len(agg.Groups),
		Limit:         pq.Limit,
		Offset:        pq.Offset,
		NextOffset:    nextOff,
		Totals:        agg.Totals,
		Truncated:     agg.Truncated,
		Pagination:    pg,
		Filters:       pq.Filters,
		Scoped:        access.Scoped(),
	}
}

func enforceSummaryByteBudget(
	resp *SecurityFindingsSummaryResponse,
	truth *querycontract.TruthEnvelope,
	agg *decodedSummaryAggregate,
	set fields.Set,
	coverageOmissions []querycontract.TruthOmission,
) {
	truth.Truncated = agg.Truncated
	truth.Omissions = buildFindingsSummaryOmissions(*agg, coverageOmissions)

	// Measure the ?fields=-projected envelope (#12853 C2) so narrow field
	// selections fit more groups before trimming; strict < leaves room for
	// json.Encoder's trailing newline byte.
	fitsBudget := func(candidateResp SecurityFindingsSummaryResponse, candidateTruth *querycontract.TruthEnvelope) bool {
		return projectedEnvelopeBytes(candidateResp, candidateTruth, set) < maxSummaryResponseBytes
	}

	if fitsBudget(*resp, truth) || len(agg.Groups) == 0 {
		return
	}

	agg.Truncated = true
	resp.Truncated = true
	truth.Truncated = true
	truth.Omissions = buildFindingsSummaryOmissions(*agg, coverageOmissions)

	lo, hi := 0, len(agg.Groups)
	best := 0
	for lo <= hi {
		mid := lo + (hi-lo)/2
		candidate := *resp
		candidate.Groups = agg.Groups[:mid]
		candidate.Count = mid
		candidate.NextOffset = nextSecurityOffset(resp.Offset, mid, true, MaxFindingsSummaryOffset)
		candidate.Pagination = pagination.OffsetExact(mid, resp.Limit, resp.Offset, agg.TotalGroups, true, "")
		if candidate.NextOffset == nil {
			candidate.Pagination.NextArgs = nil
		}
		if fitsBudget(candidate, truth) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	agg.Groups = agg.Groups[:best]
	resp.Groups = agg.Groups
	resp.Count = best
	resp.NextOffset = nextSecurityOffset(resp.Offset, best, true, MaxFindingsSummaryOffset)
	resp.Pagination = pagination.OffsetExact(best, resp.Limit, resp.Offset, agg.TotalGroups, true, "")
	if resp.NextOffset == nil {
		resp.Pagination.NextArgs = nil
	}
	truth.Omissions = buildFindingsSummaryOmissions(*agg, coverageOmissions)
}

func buildFindingsSummaryOmissions(
	agg decodedSummaryAggregate,
	coverageOmissions []querycontract.TruthOmission,
) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if agg.TotalFindings == 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "findings",
			Detail:  "NOT_OBSERVED: no cloud security findings observed for query filters (collector absent or zero matching findings)",
			Total:   0,
		})
		return append(omissions, coverageOmissions...)
	}
	// #12853 A4: exploit/fix metadata only exists on vulnerability findings.
	// Threat (GuardDuty) and posture (Security Hub CSPM) findings never carry
	// it, so missing counts are computed against vuln_total only.
	if missing := agg.VulnTotal - agg.VulnExploitPopulated; missing > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "exploit_available",
			Detail:  "NOT_OBSERVED: exploit_available property is not populated on stored vulnerability CloudSecurityFinding nodes; counts reflect only vulnerability findings carrying explicit exploit_available metadata",
			Total:   missing,
		})
	}
	if missing := agg.VulnTotal - agg.VulnFixPopulated; missing > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "fix_available",
			Detail:  "NOT_OBSERVED: fix_available property is not populated on stored vulnerability CloudSecurityFinding nodes; counts reflect only vulnerability findings carrying explicit fix_available metadata",
			Total:   missing,
		})
	}
	if agg.Truncated {
		totalGroups := agg.TotalGroups
		if totalGroups < len(agg.Groups) {
			totalGroups = len(agg.Groups)
		}
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "groups",
			Detail:  "summary groups truncated to bounded group or 16 KiB response byte budget",
			Total:   totalGroups,
		})
	}
	return append(omissions, coverageOmissions...)
}
