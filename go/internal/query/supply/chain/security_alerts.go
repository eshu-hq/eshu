// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainSecurityAlertReconciliationOperation names the log.Operation
// attribute on every stage event this route emits (query_timing.go).
const supplyChainSecurityAlertReconciliationOperation = "supply_chain_security_alert_reconciliation_read"

// securityAlertReadFailedMessage is this route's fixed failure body (#7674); the
// response never carries err.Error().
const securityAlertReadFailedMessage = "security alert reconciliation read failed"

func (h *Handler) listSecurityAlertReconciliations(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySupplyChainSecurityAlerts,
		"GET /api/v0/supply-chain/security-alerts/reconciliations",
		SecurityAlertReconciliationsCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), SecurityAlertReconciliationsCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"provider security alert reconciliations require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			SecurityAlertReconciliationsCapability,
			h.profile(),
			querycontract.RequiredProfile(SecurityAlertReconciliationsCapability),
		)
		return
	}
	limit, ok := requiredSecurityAlertReconciliationLimit(w, r)
	if !ok {
		return
	}
	if !impact.RejectUnsupportedVulnerabilityScannerFilters(w, r, impact.SecurityAlertScannerFilters()) {
		return
	}
	// Empty scoped grants return the zero-row page without resolving a selector
	// or reading the reconciliation store.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptySecurityAlertReconciliationPage(w, r, limit)
		return
	}
	repositoryID, repositoryScopeIDs, ok := h.resolveSupplyChainSecurityAlertRepositorySelector(
		w, r, querycontract.QueryParam(r, "repository_id"), SecurityAlertReconciliationsCapability,
		securityAlertSelectorRoute{operation: supplyChainSecurityAlertReconciliationOperation},
	)
	if !ok {
		return
	}
	if h.securityAlertReconciliationOutOfGrant(w, r, access, repositoryID) {
		return
	}
	filter := SecurityAlertReconciliationFilter{
		RepositoryID:               repositoryID,
		RepositoryScopeIDs:         repositoryScopeIDs,
		Provider:                   querycontract.QueryParam(r, "provider"),
		PackageID:                  querycontract.QueryParam(r, "package_id"),
		CVEID:                      querycontract.QueryParam(r, "cve_id"),
		GHSAID:                     querycontract.QueryParam(r, "ghsa_id"),
		ProviderState:              querycontract.QueryParam(r, "provider_state"),
		ReconciliationStatus:       querycontract.QueryParam(r, "reconciliation_status"),
		AfterReconciliationID:      querycontract.QueryParam(r, "after_reconciliation_id"),
		Limit:                      limit + 1,
		AllowedSourceRepositoryIDs: access.RepositorySearchIDs(),
	}
	if !filter.HasScope() {
		querycontract.WriteError(w, http.StatusBadRequest, SecurityAlertReconciliationAnchorRequiredMessage)
		return
	}
	if h.SecurityAlerts == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"provider security alert reconciliations require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			SecurityAlertReconciliationsCapability,
			h.profile(),
			querycontract.RequiredProfile(SecurityAlertReconciliationsCapability),
		)
		return
	}

	reconciliationTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainSecurityAlertReconciliationOperation, repositoryID, "security_alert_reconciliation_query")
	rows, err := h.SecurityAlerts.ListSecurityAlertReconciliations(r.Context(), filter)
	reconciliationTimer.Done(r.Context(), slog.Bool("error", err != nil))
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, SecurityAlertReconciliationsCapability) {
			return
		}
		writeStageFailure(w, r, reconciliationTimer, err, securityAlertReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]SecurityAlertReconciliationResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, SecurityAlertReconciliationResult(row))
	}
	const suggestedRollupTool = "count_security_alert_reconciliations"
	hasCursor := filter.AfterReconciliationID != ""
	var nextArgs map[string]any
	coverage := securityAlertCoverageForRows(results)
	body := map[string]any{
		"reconciliations": results,
		"count":           len(results),
		"coverage":        coverage,
		"limit":           limit,
		"truncated":       truncated,
	}
	if truncated && len(results) > 0 {
		lastID := results[len(results)-1].ReconciliationID
		body["next_cursor"] = map[string]string{
			"after_reconciliation_id": lastID,
		}
		nextArgs = map[string]any{
			"after_reconciliation_id": lastID,
		}
	}
	body["pagination"] = h.buildSecurityAlertPagination(r.Context(), filter, len(results), limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		SecurityAlertReconciliationsCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned provider alert reconciliation facts; provider alert state and Eshu impact state remain separate",
	)
	// #8803: an empty first page is classified from collector state so it never
	// reads as complete, exact, and fresh when the collector has not collected
	// the requested scope. A later cursor page that comes back empty ends a
	// stream whose earlier rows already proved collection.
	if len(results) == 0 && filter.AfterReconciliationID == "" {
		if verdict, ok := h.securityAlertEmptyAnswerVerdict(r, supplyChainSecurityAlertReconciliationOperation, repositoryID, repositoryScopeIDs, access); ok {
			applySecurityAlertCoverageVerdict(body, coverage, truth, verdict)
		}
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, truth)
}

func requiredSecurityAlertReconciliationLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > SecurityAlertReconciliationMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", SecurityAlertReconciliationMaxLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) buildSecurityAlertPagination(
	ctx context.Context,
	filter SecurityAlertReconciliationFilter,
	returned int,
	limit int,
	hasCursor bool,
	truncated bool,
	nextArgs map[string]any,
	suggestedRollupTool string,
) pagination.Metadata {
	if !truncated && !hasCursor {
		return pagination.CursorExact(returned, limit, returned, false, false, nil, suggestedRollupTool)
	}
	if h != nil && h.SecurityAlertAggregates != nil {
		aggFilter := SecurityAlertReconciliationAggregateFilter{
			RepositoryID:               filter.RepositoryID,
			RepositoryScopeIDs:         filter.RepositoryScopeIDs,
			Provider:                   filter.Provider,
			PackageID:                  filter.PackageID,
			CVEID:                      filter.CVEID,
			GHSAID:                     filter.GHSAID,
			ProviderState:              filter.ProviderState,
			ReconciliationStatus:       filter.ReconciliationStatus,
			AllowedSourceRepositoryIDs: filter.AllowedSourceRepositoryIDs,
		}
		countTimer := startSupplyChainQueryStage(ctx, h.Logger, supplyChainSecurityAlertReconciliationOperation, filter.RepositoryID, "security_alert_reconciliation_count")
		count, err := h.SecurityAlertAggregates.CountSecurityAlertReconciliations(ctx, aggFilter)
		donePaginationCountStage(ctx, countTimer, err, count.TotalReconciliations)
		if err == nil {
			return pagination.CursorExact(returned, limit, count.TotalReconciliations, hasCursor, truncated, nextArgs, suggestedRollupTool)
		}
	}
	return pagination.CursorLowerBound(returned, limit, hasCursor, truncated, nextArgs, suggestedRollupTool)
}
