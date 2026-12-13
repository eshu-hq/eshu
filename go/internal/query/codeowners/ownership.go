// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	codeownersOwnershipCapability   = "codeowners.ownership.list"
	codeownersOwnershipMaxLimit     = 200
	codeownersOwnershipDefaultLimit = 50
	codeownersOwnershipReadTimeout  = 10 * time.Second
	// codeownersOwnershipNoCursor is the "no keyset cursor" sentinel for
	// after_order_index (order_index is always >= 0), mirroring
	// OwnershipCyphers' own doc comment.
	codeownersOwnershipNoCursor = -1
)

// Fixed bodies for a failed codeowners ownership read, one per step. The
// backend error is recorded on the request span, never written to the client
// (#7674).
const (
	codeownersOwnershipReadFailedMessage  = "codeowners ownership graph read failed"
	codeownersEffectiveOwnerFailedMessage = "resolve effective repository owner failed"
)

// Handler exposes a bounded, graph-backed read of one repository's Phase 3
// DECLARES_CODEOWNER edges (issue #5419 Phase 4), plus a
// manifest-vs-codeowners effective_owner resolved via
// resolveEffectiveRepositoryOwner. It never writes to the graph or the
// service-catalog correlation store; both are read-only dependencies.
//
// It moved out of root package query (#6060 lane A L2); root keeps the
// CodeownersOwnershipHandler compatibility alias (family_codeowners_shim.go)
// so cmd/api, cmd/mcp-server, and staying tests construct it unchanged.
type Handler struct {
	Neo4j        querycontract.GraphQuery
	Content      querycontract.ContentStore
	Correlations querycontract.ServiceCatalogCorrelationStore
	Profile      querycontract.QueryProfile
	Instruments  *telemetry.Instruments
}

// OwnershipRow is one CODEOWNERS rule-to-owner declaration: a
// single DECLARES_CODEOWNER edge from the requested repository to a
// CodeownerTeam.
type OwnershipRow struct {
	Pattern    string `json:"pattern"`
	SourcePath string `json:"source_path"`
	OrderIndex int    `json:"order_index"`
	OwnerRef   string `json:"owner_ref"`
}

// Mount registers the codeowners ownership route.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/codeowners/ownership", h.ListOwnership)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

// ListOwnership serves GET /api/v0/codeowners/ownership. It is exported
// because the staying cross-family graph-read sweep
// (graph_read_error_entity_service_test.go, which must stay in root package
// query under #6060) invokes the route method directly; Mount is the
// production path.
func (h *Handler) ListOwnership(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCodeownersOwnership,
		"GET /api/v0/codeowners/ownership",
		codeownersOwnershipCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), codeownersOwnershipCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"codeowners ownership requires authoritative graph mode",
			querycontract.ErrorCodeUnsupportedCapability,
			codeownersOwnershipCapability,
			h.profile(),
			querycontract.RequiredProfile(codeownersOwnershipCapability),
		)
		return
	}

	limit, ok := codeownersOwnershipLimit(w, r)
	if !ok {
		return
	}
	rawRepoIDs, hasRepoIDs, ok := parseRepositoryIDsParam(w, r)
	if !ok {
		return
	}
	ownerRef := querycontract.QueryParam(r, "owner_ref")
	afterRepoID := querycontract.QueryParam(r, "after_repository_id")

	rawRepoSelector := querycontract.QueryParam(r, "repository_id")
	if rawRepoSelector == "" {
		h.listBulkOwnership(w, r, limit, rawRepoIDs, hasRepoIDs, ownerRef, afterRepoID)
		return
	}
	if hasRepoIDs || ownerRef != "" || afterRepoID != "" {
		querycontract.WriteError(w, http.StatusBadRequest, "repository_id cannot be combined with repository_ids, owner_ref, or after_repository_id")
		return
	}

	afterOrderIndex, afterPattern, afterRef, ok := codeownersOwnershipCursor(w, r)
	if !ok {
		return
	}

	// Enforce scoped grants fail-closed. A grantless caller or a scoped caller
	// requesting an ungranted canonical ID receives the bounded empty page
	// immediately without touching the graph or correlation store. Non-canonical
	// selectors (repository name or org/repo slug) resolve through
	// selector.ResolveExactForAccess with the caller's access filter and are
	// re-checked against access after canonical resolution.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyCodeownersOwnership(w, r, rawRepoSelector, limit)
		return
	}
	if selector.LooksCanonicalRepositoryID(rawRepoSelector) && access.Scoped() && !access.AllowsRepositoryID(rawRepoSelector) {
		h.writeEmptyCodeownersOwnership(w, r, rawRepoSelector, limit)
		return
	}

	if h.Neo4j == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"codeowners ownership requires the authoritative graph",
			querycontract.ErrorCodeBackendUnavailable,
			codeownersOwnershipCapability,
			h.profile(),
			querycontract.RequiredProfile(codeownersOwnershipCapability),
		)
		return
	}

	queryCtx, cancel := context.WithTimeout(r.Context(), codeownersOwnershipReadTimeout)
	defer cancel()

	repoID, ok := h.resolveSingleRepositorySelector(queryCtx, w, r, rawRepoSelector, access, limit)
	if !ok {
		return
	}

	rows, err := loadCodeownersOwnershipRows(
		queryCtx,
		h.Neo4j,
		repoID,
		afterOrderIndex,
		afterPattern,
		afterRef,
		limit+1,
	)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersOwnershipReadFailedMessage)
		return
	}

	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]OwnershipRow, 0, len(rows))
	var lastOrderIndex int
	var lastPattern, lastRef string
	for _, row := range rows {
		results = append(results, OwnershipRow{
			Pattern:    querycontract.StringVal(row, "pattern"),
			SourcePath: querycontract.StringVal(row, "source_path"),
			OrderIndex: querycontract.IntVal(row, "order_index"),
			OwnerRef:   querycontract.StringVal(row, "owner_ref"),
		})
		lastOrderIndex = querycontract.IntVal(row, "order_index")
		lastPattern = querycontract.StringVal(row, "pattern")
		lastRef = querycontract.StringVal(row, "owner_ref")
	}

	effectiveOwner, defaultOwners, err := resolveEffectiveRepositoryOwner(queryCtx, h.Neo4j, h.Correlations, repoID)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersEffectiveOwnerFailedMessage)
		return
	}

	body := map[string]any{
		"ownership":       results,
		"repository_id":   repoID,
		"count":           len(results),
		"limit":           limit,
		"truncated":       truncated,
		"effective_owner": effectiveOwner,
		"default_owners":  defaultOwners,
	}
	var nextArgs map[string]any
	if truncated {
		nextArgs = map[string]any{
			"after_order_index": lastOrderIndex,
			"after_pattern":     lastPattern,
			"after_ref":         lastRef,
		}
		body["next_cursor"] = nextArgs
	}
	body["pagination"] = pagination.CursorLowerBound(len(results), limit, afterOrderIndex != codeownersOwnershipNoCursor, truncated, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved from the Phase 3 DECLARES_CODEOWNER graph edges for the requested repository, with effective_owner resolved against the reducer's service-catalog correlation store when present",
	))
}

func (h *Handler) resolveSingleRepositorySelector(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	rawSelector string,
	access querycontract.RepositoryAccessFilter,
	limit int,
) (string, bool) {
	repoID, err := selector.ResolveExactForAccess(ctx, h.Neo4j, h.Content, rawSelector, access)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return "", false
		}
		if selector.WriteLookupFailure(w, r, err) {
			return "", false
		}
		if selector.IsNotFound(err) {
			if access.Scoped() {
				h.writeEmptyCodeownersOwnership(w, r, rawSelector, limit)
				return "", false
			}
			querycontract.WriteError(w, http.StatusNotFound, err.Error())
			return "", false
		}
		if selector.WriteAmbiguousError(w, r, err, codeownersOwnershipCapability) {
			return "", false
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, selector.LookupFailureMessage)
		return "", false
	}
	if access.Scoped() && !access.AllowsRepositoryID(repoID) {
		h.writeEmptyCodeownersOwnership(w, r, rawSelector, limit)
		return "", false
	}
	return repoID, true
}

// codeownersOwnershipLimit resolves the bounded limit parameter, defaulting
// to 50 when absent and rejecting values outside 1..200.
func codeownersOwnershipLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return codeownersOwnershipDefaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > codeownersOwnershipMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", codeownersOwnershipMaxLimit))
		return 0, false
	}
	return limit, true
}

// codeownersOwnershipCursor resolves the three-part keyset cursor. All three
// components must be provided together (or none); after_order_index defaults
// to the codeownersOwnershipNoCursor sentinel.
func codeownersOwnershipCursor(w http.ResponseWriter, r *http.Request) (afterOrderIndex int, afterPattern, afterRef string, ok bool) {
	rawOrderIndex := strings.TrimSpace(querycontract.QueryParam(r, "after_order_index"))
	afterPattern = querycontract.QueryParam(r, "after_pattern")
	afterRef = querycontract.QueryParam(r, "after_ref")

	present := 0
	for _, v := range []string{rawOrderIndex, afterPattern, afterRef} {
		if v != "" {
			present++
		}
	}
	if present == 0 {
		return codeownersOwnershipNoCursor, "", "", true
	}
	if present != 3 {
		querycontract.WriteError(w, http.StatusBadRequest, "after_order_index, after_pattern, and after_ref must be provided together")
		return 0, "", "", false
	}
	parsed, err := strconv.Atoi(rawOrderIndex)
	if err != nil || parsed < 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "after_order_index must be a non-negative integer")
		return 0, "", "", false
	}
	return parsed, afterPattern, afterRef, true
}

// writeEmptyCodeownersOwnership returns the bounded zero-row page used when a
// scoped caller's grant does not include repoID. It reports the same shape as
// a real "no CODEOWNERS rules" answer -- empty ownership, no next_cursor, and
// a zero-value effective_owner -- without reading the DECLARES_CODEOWNER graph
// or the service-catalog correlation store, so a scoped caller cannot
// distinguish "out of grant" from "granted but genuinely empty" and cannot use
// either read path to probe an ungranted repository's ownership.
func (h *Handler) writeEmptyCodeownersOwnership(
	w http.ResponseWriter,
	r *http.Request,
	repoID string,
	limit int,
) {
	body := map[string]any{
		"ownership":       []OwnershipRow{},
		"repository_id":   repoID,
		"count":           0,
		"limit":           limit,
		"truncated":       false,
		"pagination":      pagination.CursorLowerBound(0, limit, false, false, nil, ""),
		"effective_owner": EffectiveRepositoryOwner{},
		"default_owners":  []string{},
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"scoped token grants do not include the requested repository; ownership and effective_owner are withheld without reading the DECLARES_CODEOWNER graph or the service-catalog correlation store",
	))
}
