// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// supplyChainContainerImageAggregateOperation names the log.Operation
// attribute on every stage event these routes emit (query_timing.go).
const supplyChainContainerImageAggregateOperation = "supply_chain_container_image_aggregate_read"

// Fixed failure bodies for this route's reads (#7674); the response never
// carries err.Error().
const (
	containerImageCountReadFailedMessage     = "container image identity count read failed"
	containerImageInventoryReadFailedMessage = "container image identity inventory read failed"
)

// ContainerImageIdentityAggregateCapability is the capability string that
// gates the cheap-summary container-image-identity aggregate (count) route,
// distinct from ContainerImageIdentitiesCapability's row-level list route: a
// caller may be authorized for one without the other.
const ContainerImageIdentityAggregateCapability = "supply_chain.container_image_identities.aggregate"

// containerImageIdentityAggregateRoutes registers the cheap-summary aggregate
// routes alongside the existing identity list route. The
// Handler.Mount in handler.go invokes it.
func (h *Handler) containerImageIdentityAggregateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/supply-chain/container-images/identities/count", h.countContainerImageIdentities)
	mux.HandleFunc("GET /api/v0/supply-chain/container-images/identities/inventory", h.containerImageIdentityInventory)
}

func (h *Handler) countContainerImageIdentities(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryContainerImageIdentityAggregate,
		"GET /api/v0/supply-chain/container-images/identities/count",
		ContainerImageIdentityAggregateCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ContainerImageIdentityAggregateCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"container image identity aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ContainerImageIdentityAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ContainerImageIdentityAggregateCapability),
		)
		return
	}
	if h.ContainerImageAggregates == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"container image identity aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ContainerImageIdentityAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ContainerImageIdentityAggregateCapability),
		)
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyContainerImageIdentityCount(w, r)
		return
	}
	sourceRepositoryID, ok := h.resolveContainerImageSourceRepositorySelector(w, r, querycontract.QueryParam(r, "source_repository_id"), access, ContainerImageIdentityAggregateCapability)
	if !ok {
		return
	}
	filter := containerImageIdentityAggregateFilterFromRequest(r, sourceRepositoryID)
	filter.AllowedSourceRepositoryIDs = access.RepositorySearchIDs()
	if !validateContainerImageIdentityAggregateOutcome(w, filter) {
		return
	}
	countTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainContainerImageAggregateOperation, filter.SourceRepositoryID, "container_image_aggregate_count")
	count, err := h.ContainerImageAggregates.CountContainerImageIdentities(r.Context(), filter)
	countTimer.Done(r.Context(), slog.Bool("error", err != nil))
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ContainerImageIdentityAggregateCapability) {
			return
		}
		writeStageFailure(w, r, countTimer, err, containerImageCountReadFailedMessage)
		return
	}
	body := map[string]any{
		"total_identities":     count.TotalIdentities,
		"by_outcome":           count.ByOutcome,
		"by_identity_strength": count.ByIdentityStrength,
		"scope":                containerImageIdentityAggregateScope(filter),
	}
	if filter.SourceRepositoryID != "" {
		body["source_bridge"] = containerImageIdentityAggregateSourceBridge(filter.SourceRepositoryID, count)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		ContainerImageIdentityAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned container image identity facts; outcome and identity_strength stay separate",
	))
}

func (h *Handler) containerImageIdentityInventory(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryContainerImageIdentityAggregate,
		"GET /api/v0/supply-chain/container-images/identities/inventory",
		ContainerImageIdentityAggregateCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ContainerImageIdentityAggregateCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"container image identity aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeUnsupportedCapability,
			ContainerImageIdentityAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ContainerImageIdentityAggregateCapability),
		)
		return
	}
	if h.ContainerImageAggregates == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"container image identity aggregates require the Postgres reducer read model",
			querycontract.ErrorCodeBackendUnavailable,
			ContainerImageIdentityAggregateCapability,
			h.profile(),
			querycontract.RequiredProfile(ContainerImageIdentityAggregateCapability),
		)
		return
	}

	dimension := ContainerImageIdentityInventoryDimension(querycontract.QueryParam(r, "group_by"))
	if dimension == "" {
		dimension = ContainerImageIdentityInventoryByOutcome
	}
	if !isSupportedContainerImageIdentityDimension(dimension) {
		querycontract.WriteError(w, http.StatusBadRequest, "group_by must be one of outcome, identity_strength, repository_id")
		return
	}
	limit, ok := parseContainerImageIdentityAggregateLimit(w, r)
	if !ok {
		return
	}
	offset, ok := parseContainerImageIdentityAggregateOffset(w, r)
	if !ok {
		return
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyContainerImageIdentityInventory(w, r, dimension, limit, offset)
		return
	}
	sourceRepositoryID, ok := h.resolveContainerImageSourceRepositorySelector(w, r, querycontract.QueryParam(r, "source_repository_id"), access, ContainerImageIdentityAggregateCapability)
	if !ok {
		return
	}
	filter := containerImageIdentityAggregateFilterFromRequest(r, sourceRepositoryID)
	filter.AllowedSourceRepositoryIDs = access.RepositorySearchIDs()
	if !validateContainerImageIdentityAggregateOutcome(w, filter) {
		return
	}

	inventoryTimer := startSupplyChainQueryStage(r.Context(), h.Logger, supplyChainContainerImageAggregateOperation, filter.SourceRepositoryID, "container_image_aggregate_inventory")
	rows, err := h.ContainerImageAggregates.ContainerImageIdentityInventory(r.Context(), filter, dimension, limit+1, offset)
	inventoryTimer.Done(r.Context(), slog.Bool("error", err != nil))
	if err != nil {
		// #7549: a stale or timed-out guarded PostgreSQL reader answers the
		// retryable 503 envelope. The mapped verdict is not a handler-owned
		// 500, so it returns before writeStageFailure.
		if querycontract.WriteGraphReadError(w, r, err, ContainerImageIdentityAggregateCapability) {
			return
		}
		writeStageFailure(w, r, inventoryTimer, err, containerImageInventoryReadFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	nextOffset := NextContainerImageIdentityAggregateOffset(offset, limit, truncated)
	meta := pagination.OffsetLowerBound(len(rows), limit, offset, truncated, "count_container_image_identities")
	if nextOffset == nil {
		meta.NextArgs = nil
	}
	body := map[string]any{
		"buckets":     rows,
		"count":       len(rows),
		"limit":       limit,
		"offset":      offset,
		"group_by":    string(dimension),
		"truncated":   truncated,
		"next_offset": nextOffset,
		"pagination":  meta,
		"scope":       containerImageIdentityAggregateScope(filter),
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		ContainerImageIdentityAggregateCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-owned container image identity facts; one grouped bucket per row, ordered by count desc",
	))
}

func containerImageIdentityAggregateFilterFromRequest(
	r *http.Request,
	sourceRepositoryID string,
) ContainerImageIdentityAggregateFilter {
	return ContainerImageIdentityAggregateFilter{
		Digest:             querycontract.QueryParam(r, "digest"),
		ImageRef:           querycontract.QueryParam(r, "image_ref"),
		SourceRepositoryID: sourceRepositoryID,
		RepositoryID:       querycontract.QueryParam(r, "repository_id"),
		Outcome:            querycontract.QueryParam(r, "outcome"),
	}
}

func containerImageIdentityAggregateScope(filter ContainerImageIdentityAggregateFilter) map[string]string {
	out := map[string]string{}
	if filter.Digest != "" {
		out["digest"] = filter.Digest
	}
	if filter.ImageRef != "" {
		out["image_ref"] = filter.ImageRef
	}
	if filter.SourceRepositoryID != "" {
		out["source_repository_id"] = filter.SourceRepositoryID
	}
	if filter.RepositoryID != "" {
		out["repository_id"] = filter.RepositoryID
	}
	if filter.Outcome != "" {
		out["outcome"] = filter.Outcome
	}
	return out
}

func containerImageIdentityAggregateSourceBridge(
	sourceRepositoryID string,
	count ContainerImageIdentityAggregateCount,
) ContainerImageIdentitySourceBridge {
	bridge := ContainerImageIdentitySourceBridge{SourceRepositoryID: sourceRepositoryID}
	if count.TotalIdentities == 0 {
		bridge.MissingEvidence = []string{
			"deployment_image_reference_missing",
			"image_registry_observation_missing",
			"source_to_image_correlation_missing",
		}
	}
	return bridge
}

// validateContainerImageIdentityAggregateOutcome rejects unknown outcome
// filters with a 400 so a typo like `outcome=exact-digest` does not silently
// return zero counts. Mirrors the same guard on the list endpoint
// (handler.go), which enumerates only `exact_digest` and `tag_resolved`
// — the same values advertised in OpenAPI for these aggregate routes.
func validateContainerImageIdentityAggregateOutcome(w http.ResponseWriter, filter ContainerImageIdentityAggregateFilter) bool {
	if filter.Outcome == "" || isSupportedContainerImageIdentityOutcome(filter.Outcome) {
		return true
	}
	querycontract.WriteError(w, http.StatusBadRequest, "outcome must be exact_digest or tag_resolved")
	return false
}

func isSupportedContainerImageIdentityDimension(d ContainerImageIdentityInventoryDimension) bool {
	switch d {
	case ContainerImageIdentityInventoryByOutcome,
		ContainerImageIdentityInventoryByIdentityStrength,
		ContainerImageIdentityInventoryByRepository:
		return true
	default:
		return false
	}
}

const (
	containerImageIdentityAggregateDefaultLimit = 100
	containerImageIdentityAggregateMinLimit     = 1
	// containerImageIdentityAggregateMaxOffset matches the OpenAPI offset
	// bound and keeps Postgres OFFSET scans bounded. Past this point callers
	// should narrow scope (repository_id, outcome) or fall back to the list
	// endpoint with anchored pagination.
	containerImageIdentityAggregateMaxOffset = 10000
)

func parseContainerImageIdentityAggregateLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "limit")
	if raw == "" {
		return containerImageIdentityAggregateDefaultLimit, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if parsed < containerImageIdentityAggregateMinLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if parsed > ContainerImageIdentityAggregateMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, "limit exceeds maximum")
		return 0, false
	}
	return parsed, true
}

func parseContainerImageIdentityAggregateOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "offset")
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return 0, false
	}
	if parsed > containerImageIdentityAggregateMaxOffset {
		querycontract.WriteError(w, http.StatusBadRequest, "offset exceeds maximum")
		return 0, false
	}
	return parsed, true
}

// NextContainerImageIdentityAggregateOffset returns the next offset when a
// truncated page can be continued without exceeding the documented offset
// bound, and nil otherwise. Callers serialize the nil as JSON null so
// generated clients see a clean end-of-stream marker.
func NextContainerImageIdentityAggregateOffset(offset, limit int, truncated bool) any {
	if !truncated {
		return nil
	}
	next := offset + limit
	if next > containerImageIdentityAggregateMaxOffset {
		return nil
	}
	return next
}
