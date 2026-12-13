// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainAdvisoryCatalogOperation names the log.Operation attribute on
// every stage event this route emits (query_timing.go).
const supplyChainAdvisoryCatalogOperation = "supply_chain_advisory_catalog_read"

// advisoryCatalogReadFailedMessage is this route's fixed failure body (#7674); the
// response never carries err.Error().
const advisoryCatalogReadFailedMessage = "advisory catalog read failed"

// listAdvisoryCatalog returns a bounded, browsable page of the known
// vulnerability-intelligence catalog from active vulnerability source facts.
//
// Unlike GET /api/v0/supply-chain/advisories/evidence, this surface needs no
// advisory, package, repository, service, or workload anchor: it lists canonical
// advisories so the console can browse CVE intelligence that is not yet
// reachable in any indexed service. Rows are summary-only source intelligence
// and do not imply repository, image, workload, or deployment impact; service
// reachability remains the separate supply-chain impact findings surface.
//
// GET /api/v0/supply-chain/advisories
func (h *Handler) listAdvisoryCatalog(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryAdvisoryCatalog,
		"GET /api/v0/supply-chain/advisories",
		advisory.CatalogCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), advisory.CatalogCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"advisory catalog requires the Postgres vulnerability source fact read model",
			querycontract.ErrorCodeUnsupportedCapability,
			advisory.CatalogCapability,
			h.profile(),
			querycontract.RequiredProfile(advisory.CatalogCapability),
		)
		return
	}
	limit, ok := requiredAdvisoryCatalogLimit(w, r)
	if !ok {
		return
	}
	kevOnly, ok := parseAdvisoryCatalogKEVOnly(w, r)
	if !ok {
		return
	}
	afterCVSS, afterKey, ok := parseAdvisoryCatalogCursor(w, r)
	if !ok {
		return
	}
	if h.AdvisoryCatalog == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"advisory catalog requires the Postgres vulnerability source fact read model",
			querycontract.ErrorCodeBackendUnavailable,
			advisory.CatalogCapability,
			h.profile(),
			querycontract.RequiredProfile(advisory.CatalogCapability),
		)
		return
	}
	filter := advisory.CatalogFilter{
		Severity:  querycontract.QueryParam(r, "severity"),
		Ecosystem: querycontract.QueryParam(r, "ecosystem"),
		Query:     querycontract.QueryParam(r, "q"),
		KEVOnly:   kevOnly,
		AfterCVSS: afterCVSS,
		AfterKey:  afterKey,
		Limit:     limit + 1,
	}
	catalogTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainAdvisoryCatalogOperation, "", "advisory_catalog_query")
	page, err := h.AdvisoryCatalog.ListAdvisoryCatalog(r.Context(), filter)
	if page.ReadRoute != "" {
		span.SetAttributes(attribute.String(advisory.CatalogReadRouteSpanAttr, page.ReadRoute))
	}
	catalogTimer.Done(
		r.Context(),
		slog.Bool("error", err != nil),
		slog.String("read_route", page.ReadRoute),
	)
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, advisory.CatalogCapability) {
			return
		}
		writeStageFailure(w, r, catalogTimer, err, advisoryCatalogReadFailedMessage)
		return
	}
	rows := page.Rows
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	hasCursor := filter.AfterKey != ""
	var nextArgs map[string]any
	body := map[string]any{
		"advisories": rows,
		"count":      len(rows),
		"limit":      limit,
		"scope":      advisoryCatalogResponseScope(filter),
		"truncated":  truncated,
	}
	if truncated && len(rows) > 0 {
		last := rows[len(rows)-1]
		nextCursor := map[string]any{
			"after_cvss":         last.CVSSScore,
			"after_advisory_key": last.Key,
		}
		body["next_cursor"] = nextCursor
		nextArgs = map[string]any{
			"after_cvss":         last.CVSSScore,
			"after_advisory_key": last.Key,
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(rows), limit, hasCursor, truncated, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		advisory.CatalogCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from active vulnerability source facts; rows are known CVE intelligence and do not imply repository, image, workload, or deployment impact, which remains the separate supply-chain impact findings surface",
	))
}

// advisoryCatalogResponseScope echoes the applied catalog filters so callers can
// confirm the browse scope and detect dropped filters.
func advisoryCatalogResponseScope(filter advisory.CatalogFilter) map[string]any {
	scope := map[string]any{}
	if filter.Severity != "" {
		scope["severity"] = filter.Severity
	}
	if filter.Ecosystem != "" {
		scope["ecosystem"] = filter.Ecosystem
	}
	if filter.Query != "" {
		scope["q"] = filter.Query
	}
	if filter.KEVOnly {
		scope["kev"] = true
	}
	return scope
}

// requiredAdvisoryCatalogLimit enforces an explicit, bounded page size so an
// unscoped catalog browse cannot return the whole fact corpus.
func requiredAdvisoryCatalogLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > advisory.CatalogMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", advisory.CatalogMaxLimit))
		return 0, false
	}
	return limit, true
}

// parseAdvisoryCatalogKEVOnly parses the optional kev boolean. Default false so
// the catalog lists all known advisories; anything other than true/false is a
// 400.
func parseAdvisoryCatalogKEVOnly(w http.ResponseWriter, r *http.Request) (bool, bool) {
	raw := querycontract.QueryParam(r, "kev")
	if raw == "" {
		return false, true
	}
	switch raw {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		querycontract.WriteError(w, http.StatusBadRequest, "kev must be true or false")
		return false, false
	}
}

// parseAdvisoryCatalogCursor reads the optional keyset cursor. Both after_cvss
// and after_advisory_key must be supplied together; supplying one without the
// other is a 400 so callers cannot request a non-deterministic continuation.
func parseAdvisoryCatalogCursor(w http.ResponseWriter, r *http.Request) (float64, string, bool) {
	rawCVSS := querycontract.QueryParam(r, "after_cvss")
	rawKey := querycontract.QueryParam(r, "after_advisory_key")
	if rawCVSS == "" && rawKey == "" {
		return 0, "", true
	}
	if rawCVSS == "" || rawKey == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "after_cvss and after_advisory_key must be provided together")
		return 0, "", false
	}
	cvss, err := strconv.ParseFloat(rawCVSS, 64)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, "after_cvss must be a number")
		return 0, "", false
	}
	return cvss, rawKey, true
}
