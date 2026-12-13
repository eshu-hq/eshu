// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainImpactAggregateOperation names the log.Operation attribute on
// every stage event these routes emit (query_timing.go).
const supplyChainImpactAggregateOperation = "supply_chain_impact_aggregate_read"

// Fixed failure bodies for this route's reads (#7674); the response never
// carries err.Error().
const (
	impactCountReadFailedMessage     = "supply-chain impact finding count read failed"
	impactInventoryReadFailedMessage = "supply-chain impact inventory read failed"
)

// ImpactAggregateCapability is the capability string that gates the
// cheap-summary impact-findings aggregate routes (count and inventory),
// distinct from ImpactFindingsCapability's row-level list route: a caller
// may be authorized for one without the other.
const ImpactAggregateCapability = "supply_chain.impact_findings.aggregate"

// supplyChainImpactAggregateRoutes registers the cheap-summary aggregate routes
// alongside the existing impact findings list route. Mount is the file-local
// installer; the Handler.Mount in handler.go invokes it.
func (h *Handler) supplyChainImpactAggregateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/supply-chain/impact/findings/count", h.countImpactFindings)
	mux.HandleFunc("GET /api/v0/supply-chain/impact/inventory", h.impactInventory)
}

func (h *Handler) countImpactFindings(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySupplyChainImpactAggregate,
		"GET /api/v0/supply-chain/impact/findings/count",
		ImpactAggregateCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ImpactAggregateCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"supply-chain impact aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ImpactAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactAggregateCapability),
		)
		return
	}
	if h.ImpactAggregates == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"supply-chain impact aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ImpactAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactAggregateCapability),
		)
		return
	}
	if !impact.RejectUnsupportedVulnerabilityScannerFilters(w, r, impact.FindingsScannerFilters()) {
		return
	}

	// Empty scoped grants return the zero-count shape without reading the
	// aggregate store or resolving a repository selector. The profile is
	// parsed first so the echo names the profile actually used.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		emptyProfile, ok := impact.RequestedProfile(w, r)
		if !ok {
			return
		}
		h.writeEmptyImpactCount(w, r, emptyProfile)
		return
	}
	filter, ok := h.supplyChainImpactAggregateFilterFromRequest(w, r, access)
	if !ok {
		return
	}
	profile := requestedSupplyChainImpactAggregateProfile(filter)

	countTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactAggregateOperation, filter.RepositoryID, "impact_aggregate_count")
	readCtx, routeObserver := impact.WithReadRouteObserver(r.Context())
	count, err := h.ImpactAggregates.CountSupplyChainImpactFindings(readCtx, filter)
	countTimer.Done(r.Context(), append(readRouteAttrs(routeObserver), slog.Bool("error", err != nil))...)
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ImpactAggregateCapability) {
			return
		}
		// #11169: a winners-eligible call the maintainer cannot serve
		// exactly answers 503, never an approximate total.
		if errors.Is(err, impact.ErrAggregateReadModelUnavailable) {
			h.writeImpactAggregateReadModelUnavailable(w, r, err)
			return
		}
		writeStageFailure(w, r, countTimer, err, impactCountReadFailedMessage)
		return
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"total_findings":     count.TotalFindings,
		"affected_findings":  count.AffectedFindings,
		"affected_exact":     count.AffectedExact,
		"affected_derived":   count.AffectedDerived,
		"possibly_affected":  count.PossiblyAffected,
		"not_affected":       count.NotAffected,
		"by_priority_bucket": count.ByPriorityBucket,
		"by_severity":        count.BySeverity,
		"detection_profile":  profile,
		"scope":              supplyChainImpactAggregateScope(filter),
		"freshness":          impactAggregateFreshnessBody(count.Freshness),
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		ImpactAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned impact facts; severity buckets derived from CVSS score",
	))
}

func (h *Handler) impactInventory(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQuerySupplyChainImpactAggregate,
		"GET /api/v0/supply-chain/impact/inventory",
		ImpactAggregateCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ImpactAggregateCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"supply-chain impact aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ImpactAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ImpactAggregateCapability),
		)
		return
	}
	// The service, workload, and environment dimensions resolve through their
	// own read port, so they branch before the AggregateStore nil check.
	if grouped, ok := impact.ParseGroupedInventoryDimension(querycontract.QueryParam(r, "group_by")); ok {
		h.impactGroupedInventory(w, r, grouped)
		return
	}
	if h.ImpactAggregates == nil {
		h.writeImpactAggregateBackendUnavailable(w, r)
		return
	}
	if !impact.RejectUnsupportedVulnerabilityScannerFilters(w, r, impact.FindingsScannerFilters()) {
		return
	}

	dimension := impact.InventoryDimension(querycontract.QueryParam(r, "group_by"))
	if dimension == "" {
		dimension = impact.InventoryByStatus
	}
	if !isSupportedSupplyChainImpactDimension(dimension) {
		querycontract.WriteError(w, http.StatusBadRequest, "group_by must be one of impact_status, priority_bucket, severity, repository_id, ecosystem, cve_id, package_id, service_id, workload_id, environment")
		return
	}
	limit, ok := parseSupplyChainImpactAggregateLimit(w, r)
	if !ok {
		return
	}
	offset, ok := parseSupplyChainImpactAggregateOffset(w, r)
	if !ok {
		return
	}
	// Empty scoped grants return the empty inventory page without reading the
	// aggregate store or resolving a repository selector.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		emptyProfile, ok := impact.RequestedProfile(w, r)
		if !ok {
			return
		}
		h.writeEmptyImpactInventory(w, r, dimension, limit, offset, emptyProfile)
		return
	}
	filter, ok := h.supplyChainImpactAggregateFilterFromRequest(w, r, access)
	if !ok {
		return
	}
	profile := requestedSupplyChainImpactAggregateProfile(filter)

	inventoryTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainImpactAggregateOperation, filter.RepositoryID, "impact_aggregate_inventory")
	readCtx, routeObserver := impact.WithReadRouteObserver(r.Context())
	page, err := h.ImpactAggregates.SupplyChainImpactInventory(readCtx, filter, dimension, limit+1, offset)
	inventoryTimer.Done(r.Context(), append(readRouteAttrs(routeObserver), slog.Bool("error", err != nil))...)
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ImpactAggregateCapability) {
			return
		}
		// #11169: a winners-eligible call the maintainer cannot serve
		// exactly answers 503, never approximate buckets.
		if errors.Is(err, impact.ErrAggregateReadModelUnavailable) {
			h.writeImpactAggregateReadModelUnavailable(w, r, err)
			return
		}
		writeStageFailure(w, r, inventoryTimer, err, impactInventoryReadFailedMessage)
		return
	}
	rows := page.Rows
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	body := map[string]any{
		"buckets":           rows,
		"count":             len(rows),
		"limit":             limit,
		"offset":            offset,
		"group_by":          string(dimension),
		"detection_profile": profile,
		"truncated":         truncated,
		"next_offset":       NextImpactAggregateOffset(offset, limit, truncated),
		"pagination":        impactInventoryPagination(len(rows), limit, offset, truncated),
		"scope":             supplyChainImpactAggregateScope(filter),
		"freshness":         impactAggregateFreshnessBody(page.Freshness),
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		ImpactAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned impact facts; one grouped bucket per row, ordered by count desc",
	))
}

func (h *Handler) supplyChainImpactAggregateFilterFromRequest(
	w http.ResponseWriter,
	r *http.Request,
	access querycontract.RepositoryAccessFilter,
) (impact.AggregateFilter, bool) {
	repositoryID, ok := h.resolveSupplyChainImpactRepositorySelector(w, r, querycontract.QueryParam(r, "repository_id"), access, ImpactAggregateCapability)
	if !ok {
		return impact.AggregateFilter{}, false
	}
	profile, ok := impact.RequestedProfile(w, r)
	if !ok {
		return impact.AggregateFilter{}, false
	}
	advisoryID := querycontract.QueryParam(r, "advisory_id")
	if advisoryID == "" {
		advisoryID = impact.FirstNonEmptyQueryParam(r, "ghsa_id", "osv_id")
	}
	severity, ok := impact.ParseScannerSeverity(w, r)
	if !ok {
		return impact.AggregateFilter{}, false
	}
	priorityBucket := querycontract.QueryParam(r, "priority_bucket")
	if priorityBucket != "" && !impact.ValidPriorityBucket(priorityBucket) {
		querycontract.WriteError(w, http.StatusBadRequest, "priority_bucket must be critical, high, medium, low, or informational")
		return impact.AggregateFilter{}, false
	}
	minPriorityScore, err := impact.OptionalMinPriorityScore(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return impact.AggregateFilter{}, false
	}
	suppressionState := querycontract.QueryParam(r, "suppression_state")
	if suppressionState != "" && !impact.IsSupportedSuppressionState(suppressionState) {
		querycontract.WriteError(w, http.StatusBadRequest, "suppression_state must be one of active, not_affected, accepted_risk, false_positive, ignored, expired, provider_dismissed, scope_mismatch, advisory_retracted")
		return impact.AggregateFilter{}, false
	}
	includeSuppressed, ok := impact.ParseIncludeSuppressed(w, r)
	if !ok {
		return impact.AggregateFilter{}, false
	}
	kev, err := impact.ParseKEVFilter(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return impact.AggregateFilter{}, false
	}
	reachability, err := impact.ParseReachabilityFilter(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return impact.AggregateFilter{}, false
	}
	filter := impact.AggregateFilter{
		CVEID:             querycontract.QueryParam(r, "cve_id"),
		AdvisoryID:        advisoryID,
		PackageID:         querycontract.QueryParam(r, "package_id"),
		RepositoryID:      repositoryID,
		SubjectDigest:     querycontract.QueryParam(r, "subject_digest"),
		ImageRef:          querycontract.QueryParam(r, "image_ref"),
		Status:            querycontract.QueryParam(r, "impact_status"),
		Ecosystem:         querycontract.QueryParam(r, "ecosystem"),
		WorkloadID:        querycontract.QueryParam(r, "workload_id"),
		ServiceID:         querycontract.QueryParam(r, "service_id"),
		Environment:       querycontract.QueryParam(r, "environment"),
		Severity:          severity,
		DetectionProfile:  impact.FilterProfile(profile),
		PriorityBucket:    priorityBucket,
		MinPriorityScore:  minPriorityScore,
		SuppressionState:  suppressionState,
		IncludeSuppressed: includeSuppressed,
		KEV:               kev,
		Reachability:      reachability,
	}
	if access.Scoped() {
		filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
		filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
	}
	return filter, true
}

func requestedSupplyChainImpactAggregateProfile(filter impact.AggregateFilter) string {
	if filter.DetectionProfile == impact.ProfilePrecise {
		return impact.ProfilePrecise
	}
	return impact.ProfileComprehensive
}

func supplyChainImpactAggregateScope(filter impact.AggregateFilter) map[string]string {
	out := map[string]string{}
	if filter.CVEID != "" {
		out["cve_id"] = filter.CVEID
	}
	if filter.AdvisoryID != "" {
		out["advisory_id"] = filter.AdvisoryID
	}
	if filter.PackageID != "" {
		out["package_id"] = filter.PackageID
	}
	if filter.RepositoryID != "" {
		out["repository_id"] = filter.RepositoryID
	}
	if filter.SubjectDigest != "" {
		out["subject_digest"] = filter.SubjectDigest
	}
	if filter.ImageRef != "" {
		out["image_ref"] = filter.ImageRef
	}
	if filter.Status != "" {
		out["impact_status"] = filter.Status
	}
	if filter.Ecosystem != "" {
		out["ecosystem"] = filter.Ecosystem
	}
	if filter.WorkloadID != "" {
		out["workload_id"] = filter.WorkloadID
	}
	if filter.ServiceID != "" {
		out["service_id"] = filter.ServiceID
	}
	if filter.Environment != "" {
		out["environment"] = filter.Environment
	}
	if filter.Severity != "" {
		out["severity"] = filter.Severity
	}
	out["profile"] = requestedSupplyChainImpactAggregateProfile(filter)
	if filter.PriorityBucket != "" {
		out["priority_bucket"] = filter.PriorityBucket
	}
	if filter.MinPriorityScore > 0 {
		out["min_priority_score"] = strconv.Itoa(filter.MinPriorityScore)
	}
	if filter.SuppressionState != "" {
		out["suppression_state"] = filter.SuppressionState
	}
	if filter.IncludeSuppressed {
		out["include_suppressed"] = strconv.FormatBool(filter.IncludeSuppressed)
	}
	// KEV and reachability ride the scope echo exactly like the other rank
	// filters, so a count or inventory page names the filters that narrowed
	// it. The grouped handler rejects both before reading (its SQL binds 22
	// arguments and cannot filter on either), so this echo only materializes
	// on the count and flat-inventory routes.
	if filter.KEV != "" {
		out["kev"] = filter.KEV
	}
	if filter.Reachability != "" {
		out["reachability"] = filter.Reachability
	}
	return out
}

func isSupportedSupplyChainImpactDimension(d impact.InventoryDimension) bool {
	switch d {
	case impact.InventoryByStatus,
		impact.InventoryByPriorityBucket,
		impact.InventoryBySeverity,
		impact.InventoryByRepository,
		impact.InventoryByEcosystem,
		impact.InventoryByCVE,
		impact.InventoryByPackage:
		return true
	default:
		return false
	}
}

const (
	supplyChainImpactAggregateDefaultLimit = 100
	supplyChainImpactAggregateMinLimit     = 1
	// supplyChainImpactAggregateMaxOffset matches the OpenAPI offset bound and
	// keeps Postgres OFFSET scans bounded; the page-and-iterate pattern this
	// aggregate replaces would have to fall back to the list endpoint past this
	// point.
	supplyChainImpactAggregateMaxOffset = 10000
)

func parseSupplyChainImpactAggregateLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return supplyChainImpactAggregateDefaultLimit, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if parsed < supplyChainImpactAggregateMinLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if parsed > impact.AggregateMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit exceeds maximum")
		return 0, false
	}
	return parsed, true
}

func parseSupplyChainImpactAggregateOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "offset")
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return 0, false
	}
	if parsed > supplyChainImpactAggregateMaxOffset {
		querycontract.WriteError(w, http.StatusBadRequest, "offset exceeds maximum")
		return 0, false
	}
	return parsed, true
}

// NextImpactAggregateOffset returns the next offset when a truncated
// page can be continued without exceeding the documented offset bound, and nil
// otherwise. Callers serialize the nil as JSON null so generated clients see a
// clean end-of-stream marker instead of an out-of-contract integer.
func NextImpactAggregateOffset(offset, limit int, truncated bool) any {
	if !truncated {
		return nil
	}
	next := offset + limit
	if next > supplyChainImpactAggregateMaxOffset {
		return nil
	}
	return next
}

// impactAggregateFreshnessBody renders the store freshness for the count and
// inventory envelopes. The store always sets the state: the legacy
// live-facts read reports fresh with no watermark, a winners-served answer
// fresh with the maintainer watermark.
func impactAggregateFreshnessBody(freshness impact.AggregateFreshness) map[string]any {
	body := map[string]any{"state": freshness.State}
	if freshness.LatestObservedAt != "" {
		body["latest_observed_at"] = freshness.LatestObservedAt
	}
	return body
}
