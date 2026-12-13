// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

var handlerTracer = tracing.HandlerTracer()

var validStatuses = map[string]struct{}{
	"ERROR":   {},
	"WARNING": {},
	"OK":      {},
}

var validSources = map[string]struct{}{
	"ta_check":              {},
	"security_hub":          {},
	"rds":                   {},
	"well_architected":      {},
	"compute_optimizer":     {},
	"cost_optimization_hub": {},
	"other":                 {},
}

var validGroupBy = map[string]struct{}{
	"status":      {},
	"source":      {},
	"account_id":  {},
	"aws_service": {},
	"category":    {},
}

// Handler serves Trusted Advisor check summary, checks list, and flagged
// resources list routes.
type Handler struct {
	Store       Store
	Profile     querycontract.QueryProfile
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// Mount registers all three Trusted Advisor routes on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/security/trusted-advisor/checks/summary", h.summarizeChecks)
	mux.HandleFunc("GET /api/v0/security/trusted-advisor/checks", h.listChecks)
	mux.HandleFunc("GET /api/v0/security/trusted-advisor/resources", h.listResources)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

func (h *Handler) summarizeChecks(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityTrustedAdvisorSummary, routeChecksSummary, CapabilityChecksSummary)
	defer span.End()

	finishErr := func(outcome string) {
		recordSummaryDuration(r.Context(), start, outcome)
		recordSummaryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityChecksSummary) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "trusted advisor checks summary requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityChecksSummary, h.profile(), querycontract.RequiredProfile(CapabilityChecksSummary))
		return
	}

	filter, summary, groupBy, limit, offset, err := parseCheckQuery(r, true)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordSummaryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := CheckSummaryResponse{
			GroupBy:    groupBy,
			Groups:     []cloudposture.TrustedAdvisorCheckGroup{},
			Limit:      limit,
			Offset:     offset,
			Pagination: pagination.OffsetExact(0, limit, offset, 0, false, ""),
			Filters:    summary,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityChecksSummary, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Store == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "trusted advisor read store is unavailable")
		return
	}

	filter.ScopeIDs = scopeIDs
	totals, err := h.Store.CountChecks(r.Context(), filter, groupBy, limit)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityChecksSummary) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "trusted advisor check summary failed")
		return
	}

	groups := []cloudposture.TrustedAdvisorCheckGroup{}
	truncated := false
	if groupBy != "" {
		truncated = totals.Truncated
		rawGroups := totals.Groups
		if len(rawGroups) > limit {
			truncated = true
			rawGroups = rawGroups[:limit]
		}
		if rawGroups != nil {
			groups = rawGroups
		}
	}

	totals.Groups = nil
	totals.Truncated = false
	nextOff := nextAdvisorOffset(offset, len(groups), truncated)
	var pageMeta pagination.Metadata
	if groupBy == "" {
		pageMeta = pagination.OffsetExact(0, limit, offset, 0, false, "")
	} else {
		pageMeta = pagination.OffsetLowerBound(len(groups), limit, offset, truncated, "")
		if nextOff == nil {
			pageMeta.NextArgs = nil
		}
	}
	resp := CheckSummaryResponse{
		Summary:    totals,
		GroupBy:    groupBy,
		Groups:     groups,
		Limit:      limit,
		Offset:     offset,
		NextOffset: nextOff,
		Truncated:  truncated,
		Pagination: pageMeta,
		Filters:    summary,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityChecksSummary, querycontract.TruthBasisSemanticFacts, "aggregated from indexed cloud_trusted_advisor_checks_current read model")
	if truncated {
		truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
			Section: "groups",
			Detail:  "group_limit_reached",
			Total:   len(groups),
		})
	}
	resp, truth = fitCheckSummaryBudget(resp, truth)
	recordSummaryDuration(r.Context(), start, "ok")
	span.SetAttributes(attribute.String("eshu.outcome", "ok"), attribute.Int("eshu.result_count", len(resp.Groups)), attribute.Bool("eshu.truncated", resp.Truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func (h *Handler) listChecks(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityTrustedAdvisorChecks, routeChecksList, CapabilityChecksList)
	defer span.End()

	finishErr := func(outcome string) {
		recordChecksDuration(r.Context(), start, outcome)
		recordChecksError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityChecksList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "trusted advisor checks list requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityChecksList, h.profile(), querycontract.RequiredProfile(CapabilityChecksList))
		return
	}

	filter, summary, _, limit, offset, err := parseCheckQuery(r, false)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordChecksDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := CheckListResponse{
			Checks:     []CheckItem{},
			Count:      0,
			Limit:      limit,
			Offset:     offset,
			Pagination: pagination.OffsetExact(0, limit, offset, 0, false, SuggestedRollupTool),
			Filters:    summary,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityChecksList, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Store == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "trusted advisor read store is unavailable")
		return
	}

	filter.ScopeIDs = scopeIDs
	filter.Limit = limit + 1
	filter.Offset = offset
	rows, err := h.Store.ListChecks(r.Context(), filter)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityChecksList) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "trusted advisor checks query failed")
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}

	exactTotal, hasExactTotal := 0, false
	if !truncated && (offset == 0 || len(rows) > 0) {
		exactTotal = offset + len(rows)
		hasExactTotal = true
	} else {
		cf := filter
		cf.Limit = 0
		cf.Offset = 0
		if cnt, cerr := h.Store.CountChecks(r.Context(), cf, "", 0); cerr == nil {
			exactTotal = int(cnt.TotalChecks)
			hasExactTotal = true
		}
	}

	items := make([]CheckItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, CheckItem{
			Provider:          row.Provider,
			AccountID:         row.AccountID,
			Region:            row.Region,
			CheckID:           row.CheckID,
			RecommendationARN: row.RecommendationARN,
			Name:              row.Name,
			Status:            row.Status,
			Source:            row.Source,
			AWSService:        row.AWSService,
			Category:          row.Category,
			Pillars:           row.Pillars,
			Description:       row.Description,
			RecommendedAction: row.RecommendedAction,
			ErrorCount:        row.ErrorCount,
			WarningCount:      row.WarningCount,
			OKCount:           row.OKCount,
			SuppressedCount:   row.SuppressedCount,
			ConsoleURL:        row.ConsoleURL,
			LastUpdatedAt:     row.LastUpdatedAt,
			ObservedAt:        row.ObservedAt,
		})
	}

	var pageMeta pagination.Metadata
	if hasExactTotal {
		pageMeta = pagination.OffsetExact(len(items), limit, offset, exactTotal, truncated, SuggestedRollupTool)
	} else {
		pageMeta = pagination.OffsetLowerBound(len(items), limit, offset, truncated, SuggestedRollupTool).WithMinTotalCount(offset + len(items))
	}

	resp := CheckListResponse{
		Checks:     items,
		Count:      len(items),
		Limit:      limit,
		Offset:     offset,
		Truncated:  truncated,
		Pagination: pageMeta,
		Filters:    summary,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityChecksList, querycontract.TruthBasisSemanticFacts, "served from indexed cloud_trusted_advisor_checks_current read model")
	resp, truth = fitChecksBudget(resp, truth)

	recordChecksDuration(r.Context(), start, "ok")
	span.SetAttributes(attribute.String("eshu.outcome", "ok"), attribute.Int("eshu.result_count", resp.Count), attribute.Bool("eshu.truncated", resp.Truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func (h *Handler) listResources(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(handlerTracer, r, telemetry.SpanQuerySecurityTrustedAdvisorResources, routeResourcesList, CapabilityResourcesList)
	defer span.End()

	finishErr := func(outcome string) {
		recordResourcesDuration(r.Context(), start, outcome)
		recordResourcesError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilityResourcesList) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented, "trusted advisor resources list requires cloud posture read models", querycontract.ErrorCodeUnsupportedCapability, CapabilityResourcesList, h.profile(), querycontract.RequiredProfile(CapabilityResourcesList))
		return
	}

	filter, summary, limit, offset, err := parseResourceQuery(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	scopeIDs := grantedScopeIDs(access)
	if access.Empty() || (access.Scoped() && len(scopeIDs) == 0) {
		recordResourcesDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := ResourceListResponse{
			Resources:  []ResourceItem{},
			Count:      0,
			Limit:      limit,
			Offset:     offset,
			Pagination: pagination.OffsetExact(0, limit, offset, 0, false, SuggestedRollupTool),
			Filters:    summary,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityResourcesList, querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}
	if h == nil || h.Store == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "trusted advisor read store is unavailable")
		return
	}

	filter.ScopeIDs = scopeIDs
	filter.Limit = limit + 1
	filter.Offset = offset
	rows, err := h.Store.ListResources(r.Context(), filter)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilityResourcesList) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "trusted advisor resources query failed")
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}

	exactTotal, hasExactTotal := 0, false
	if !truncated && (offset == 0 || len(rows) > 0) {
		exactTotal = offset + len(rows)
		hasExactTotal = true
	} else {
		cf := filter
		cf.Limit = 0
		cf.Offset = 0
		if total, cerr := h.Store.CountResources(r.Context(), cf); cerr == nil {
			exactTotal = int(total)
			hasExactTotal = true
		}
	}

	items := make([]ResourceItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, ResourceItem{
			Provider:           row.Provider,
			AccountID:          row.AccountID,
			Region:             row.Region,
			CheckID:            row.CheckID,
			RecommendationARN:  row.RecommendationARN,
			ResourceID:         row.ResourceID,
			TargetResourceID:   row.TargetResourceID,
			ResourceType:       row.ResourceType,
			ResourceARN:        row.ResourceARN,
			Status:             row.Status,
			Source:             row.Source,
			AWSService:         row.AWSService,
			ExclusionStatus:    row.ExclusionStatus,
			IsExcluded:         row.IsExcluded,
			CorrelationAnchors: row.CorrelationAnchors,
			Metadata:           row.Metadata,
			LastUpdatedAt:      row.LastUpdatedAt,
			ObservedAt:         row.ObservedAt,
		})
	}

	var pageMeta pagination.Metadata
	if hasExactTotal {
		pageMeta = pagination.OffsetExact(len(items), limit, offset, exactTotal, truncated, SuggestedRollupTool)
	} else {
		pageMeta = pagination.OffsetLowerBound(len(items), limit, offset, truncated, SuggestedRollupTool).WithMinTotalCount(offset + len(items))
	}

	resp := ResourceListResponse{
		Resources:  items,
		Count:      len(items),
		Limit:      limit,
		Offset:     offset,
		Truncated:  truncated,
		Pagination: pageMeta,
		Filters:    summary,
		Scoped:     access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilityResourcesList, querycontract.TruthBasisSemanticFacts, "served from indexed cloud_trusted_advisor_resources_current read model")
	resp, truth = fitResourcesBudget(resp, truth)

	recordResourcesDuration(r.Context(), start, "ok")
	span.SetAttributes(attribute.String("eshu.outcome", "ok"), attribute.Int("eshu.result_count", resp.Count), attribute.Bool("eshu.truncated", resp.Truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}
