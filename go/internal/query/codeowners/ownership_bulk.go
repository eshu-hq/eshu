// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	// codeownersBulkMaxRepositories caps the explicit repository_ids selector
	// filter on bulk CODEOWNERS reads.
	codeownersBulkMaxRepositories = 100
	// codeownersBulkMaxEdgeLimit bounds the single-query DECLARES_CODEOWNER
	// edge hydration for one page of repositories.
	codeownersBulkMaxEdgeLimit = 10000
)

// RepositoryOwnershipSummary is one repository's summarized CODEOWNERS
// ownership returned by bulk / owner-filtered reads on
// GET /api/v0/codeowners/ownership.
type RepositoryOwnershipSummary struct {
	RepositoryID       string            `json:"repository_id"`
	RepositoryName     string            `json:"repository_name,omitempty"`
	DefaultOwners      []string          `json:"default_owners"`
	PathOverrideOwners []PathOverrideRow `json:"path_override_owners"`
	HasCodeowners      bool              `json:"has_codeowners"`
	RuleCount          int               `json:"rule_count"`
}

type bulkRepoEntry struct {
	id   string
	name string
}

// listBulkOwnership serves bounded bulk, repository_ids-filtered, or
// owner_ref-filtered reads on GET /api/v0/codeowners/ownership when
// repository_id is omitted.
func (h *Handler) listBulkOwnership(
	w http.ResponseWriter,
	r *http.Request,
	limit int,
	rawRepoIDs []string,
	hasRepoIDsFilter bool,
	ownerRef string,
	afterRepoID string,
) {
	if strings.TrimSpace(querycontract.QueryParam(r, "after_order_index")) != "" ||
		querycontract.QueryParam(r, "after_pattern") != "" ||
		querycontract.QueryParam(r, "after_ref") != "" {
		querycontract.WriteError(w, http.StatusBadRequest, "after_order_index, after_pattern, and after_ref require repository_id")
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		h.writeEmptyBulkCodeownersOwnership(w, r, limit, nil, ownerRef)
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

	var resolvedRepoIDs []string
	if hasRepoIDsFilter {
		var ok bool
		resolvedRepoIDs, ok = h.resolveBulkRepositorySelectors(queryCtx, w, r, rawRepoIDs, access)
		if !ok {
			return
		}
		if len(resolvedRepoIDs) == 0 {
			h.writeEmptyBulkCodeownersOwnership(w, r, limit, []string{}, ownerRef)
			return
		}
	}

	var (
		pageRepos []bulkRepoEntry
		truncated bool
		err       error
	)

	switch {
	case ownerRef != "":
		rows, readErr := loadBulkCodeownersReposByOwner(queryCtx, h.Neo4j, ownerRef, resolvedRepoIDs, afterRepoID, access, limit+1)
		if readErr != nil {
			err = readErr
		} else {
			pageRepos, truncated = decodeBulkRepoPage(rows, limit, access)
		}
	case hasRepoIDsFilter:
		filtered := make([]string, 0, len(resolvedRepoIDs))
		for _, id := range resolvedRepoIDs {
			if afterRepoID != "" && id <= afterRepoID {
				continue
			}
			filtered = append(filtered, id)
		}
		if len(filtered) > limit {
			truncated = true
			filtered = filtered[:limit]
		}
		pageRepos = make([]bulkRepoEntry, 0, len(filtered))
		for _, id := range filtered {
			pageRepos = append(pageRepos, bulkRepoEntry{id: id})
		}
	default:
		rows, readErr := loadBulkCodeownersRepos(queryCtx, h.Neo4j, afterRepoID, access, limit+1)
		if readErr != nil {
			err = readErr
		} else {
			pageRepos, truncated = decodeBulkRepoPage(rows, limit, access)
		}
	}
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersOwnershipReadFailedMessage)
		return
	}

	summaries, err := h.hydrateBulkRepoSummaries(queryCtx, pageRepos)
	if err != nil {
		if querycontract.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersOwnershipReadFailedMessage)
		return
	}

	body := map[string]any{
		"repositories": summaries,
		"count":        len(summaries),
		"limit":        limit,
		"truncated":    truncated,
		"filters":      buildBulkFilters(resolvedRepoIDs, hasRepoIDsFilter, ownerRef),
	}
	if truncated && len(summaries) > 0 {
		body["next_cursor"] = map[string]any{
			"after_repository_id": summaries[len(summaries)-1].RepositoryID,
		}
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved from the Phase 3 DECLARES_CODEOWNER graph edges across the bounded repository page using catch-all precedence",
	))
}

func (h *Handler) resolveBulkRepositorySelectors(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	rawSelectors []string,
	access querycontract.RepositoryAccessFilter,
) ([]string, bool) {
	seen := make(map[string]struct{}, len(rawSelectors))
	resolved := make([]string, 0, len(rawSelectors))
	for _, rawSel := range rawSelectors {
		repoID, err := selector.ResolveExactForAccess(ctx, h.Neo4j, h.Content, rawSel, access)
		if err != nil {
			if querycontract.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
				return nil, false
			}
			if selector.WriteLookupFailure(w, r, err) {
				return nil, false
			}
			if selector.IsNotFound(err) {
				// Fail closed without leaking whether an ungranted or unknown
				// repository exists in bulk mode.
				continue
			}
			if selector.WriteAmbiguousError(w, r, err, codeownersOwnershipCapability) {
				return nil, false
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, selector.LookupFailureMessage)
			return nil, false
		}
		if repoID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(repoID) {
			continue
		}
		if _, dup := seen[repoID]; dup {
			continue
		}
		seen[repoID] = struct{}{}
		resolved = append(resolved, repoID)
	}
	slices.Sort(resolved)
	return resolved, true
}

func (h *Handler) hydrateBulkRepoSummaries(
	ctx context.Context,
	pageRepos []bulkRepoEntry,
) ([]RepositoryOwnershipSummary, error) {
	if len(pageRepos) == 0 {
		return []RepositoryOwnershipSummary{}, nil
	}
	repoIDs := make([]string, 0, len(pageRepos))
	nameByID := make(map[string]string, len(pageRepos))
	for _, entry := range pageRepos {
		repoIDs = append(repoIDs, entry.id)
		if entry.name != "" {
			nameByID[entry.id] = entry.name
		}
	}

	edgeLimit := len(repoIDs) * codeownersOwnershipMaxLimit
	if edgeLimit < codeownersOwnershipMaxLimit {
		edgeLimit = codeownersOwnershipMaxLimit
	}
	if edgeLimit > codeownersBulkMaxEdgeLimit {
		edgeLimit = codeownersBulkMaxEdgeLimit
	}

	edgeRows, err := loadBulkCodeownersEdgesForRepos(ctx, h.Neo4j, repoIDs, edgeLimit)
	if err != nil {
		return nil, err
	}

	rowsByRepo := make(map[string][]OwnershipRow, len(pageRepos))
	for _, row := range edgeRows {
		repoID := querycontract.StringVal(row, "repository_id")
		if repoID == "" {
			continue
		}
		if name := querycontract.StringVal(row, "repository_name"); name != "" && nameByID[repoID] == "" {
			nameByID[repoID] = name
		}
		rowsByRepo[repoID] = append(rowsByRepo[repoID], OwnershipRow{
			Pattern:    querycontract.StringVal(row, "pattern"),
			SourcePath: querycontract.StringVal(row, "source_path"),
			OrderIndex: querycontract.IntVal(row, "order_index"),
			OwnerRef:   querycontract.StringVal(row, "owner_ref"),
		})
	}

	summaries := make([]RepositoryOwnershipSummary, 0, len(pageRepos))
	for _, entry := range pageRepos {
		repoRows := rowsByRepo[entry.id]
		summary := SummarizeRules(repoRows)
		summaries = append(summaries, RepositoryOwnershipSummary{
			RepositoryID:       entry.id,
			RepositoryName:     nameByID[entry.id],
			DefaultOwners:      summary.EffectiveDefaultOwners(),
			PathOverrideOwners: summary.PathOverrideOwners,
			HasCodeowners:      summary.HasCodeowners,
			RuleCount:          len(repoRows),
		})
	}
	return summaries, nil
}

func loadBulkCodeownersReposByOwner(
	ctx context.Context,
	graph querycontract.GraphQuery,
	ownerRef string,
	repoIDs []string,
	afterRepoID string,
	access querycontract.RepositoryAccessFilter,
	fetchLimit int,
) ([]map[string]any, error) {
	cypher, params := BulkOwnershipReposByOwnerCypher(ownerRef, repoIDs, afterRepoID, access, fetchLimit)
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("codeowners bulk repos by owner query: %w", err)
	}
	return rows, nil
}

func loadBulkCodeownersRepos(
	ctx context.Context,
	graph querycontract.GraphQuery,
	afterRepoID string,
	access querycontract.RepositoryAccessFilter,
	fetchLimit int,
) ([]map[string]any, error) {
	cypher, params := BulkOwnershipReposCypher(afterRepoID, access, fetchLimit)
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("codeowners bulk repos query: %w", err)
	}
	return rows, nil
}

func loadBulkCodeownersEdgesForRepos(
	ctx context.Context,
	graph querycontract.GraphQuery,
	repoIDs []string,
	edgeLimit int,
) ([]map[string]any, error) {
	cypher, params := BulkOwnershipEdgesForReposCypher(repoIDs, edgeLimit)
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("codeowners bulk edges query: %w", err)
	}
	return rows, nil
}

func decodeBulkRepoPage(
	rows []map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]bulkRepoEntry, bool) {
	seen := make(map[string]struct{}, len(rows))
	entries := make([]bulkRepoEntry, 0, len(rows))
	for _, row := range rows {
		repoID := querycontract.StringVal(row, "repository_id")
		if repoID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(repoID) {
			continue
		}
		if _, dup := seen[repoID]; dup {
			continue
		}
		seen[repoID] = struct{}{}
		entries = append(entries, bulkRepoEntry{
			id:   repoID,
			name: querycontract.StringVal(row, "repository_name"),
		})
	}
	truncated := len(entries) > limit
	if truncated {
		entries = entries[:limit]
	}
	return entries, truncated
}

func buildBulkFilters(repoIDs []string, hasRepoIDsFilter bool, ownerRef string) map[string]any {
	filters := map[string]any{}
	if hasRepoIDsFilter {
		if repoIDs == nil {
			repoIDs = []string{}
		}
		filters["repository_ids"] = repoIDs
	}
	if ownerRef != "" {
		filters["owner_ref"] = ownerRef
	}
	return filters
}

func (h *Handler) writeEmptyBulkCodeownersOwnership(
	w http.ResponseWriter,
	r *http.Request,
	limit int,
	repoIDs []string,
	ownerRef string,
) {
	body := map[string]any{
		"repositories": []RepositoryOwnershipSummary{},
		"count":        0,
		"limit":        limit,
		"truncated":    false,
		"filters":      buildBulkFilters(repoIDs, repoIDs != nil, ownerRef),
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"no granted repositories matched the requested bulk CODEOWNERS filters",
	))
}

// parseRepositoryIDsParam parses comma-separated and/or repeated
// repository_ids query parameters, bounding the selector count at
// codeownersBulkMaxRepositories (100). An absent or empty-string parameter is
// treated as omitted so MCP callers forwarding an empty query value stay valid.
func parseRepositoryIDsParam(w http.ResponseWriter, r *http.Request) (selectors []string, present bool, ok bool) {
	rawValues := r.URL.Query()["repository_ids"]
	if len(rawValues) == 0 {
		return nil, false, true
	}
	anyNonEmptyRaw := false
	for _, raw := range rawValues {
		if strings.TrimSpace(raw) != "" {
			anyNonEmptyRaw = true
			break
		}
	}
	if !anyNonEmptyRaw {
		return nil, false, true
	}

	seen := make(map[string]struct{})
	out := make([]string, 0, len(rawValues))
	rawCount := 0
	for _, raw := range rawValues {
		for _, part := range strings.Split(raw, ",") {
			token := strings.TrimSpace(part)
			if token == "" {
				continue
			}
			rawCount++
			if rawCount > codeownersBulkMaxRepositories {
				querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("repository_ids must contain at most %d repositories", codeownersBulkMaxRepositories))
				return nil, true, false
			}
			if _, dup := seen[token]; dup {
				continue
			}
			seen[token] = struct{}{}
			out = append(out, token)
		}
	}
	if len(out) == 0 {
		querycontract.WriteError(w, http.StatusBadRequest, "repository_ids must contain at least one repository selector")
		return nil, true, false
	}
	return out, true, true
}
