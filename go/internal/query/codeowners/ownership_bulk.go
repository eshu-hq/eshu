// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

const (
	// codeownersBulkMaxRepositories caps the explicit repository_ids selector
	// filter on bulk CODEOWNERS reads.
	codeownersBulkMaxRepositories = 100
	// codeownersBulkMaxSelectorRows bounds the batched graph selector lookup
	// for non-canonical repository_ids selectors (10x max selectors to observe
	// ambiguity collisions while staying strictly bounded).
	codeownersBulkMaxSelectorRows = 1000
	// codeownersBulkMaxEdgeLimit bounds the single-query DECLARES_CODEOWNER
	// edge hydration for one page of repositories (probed with +1 for overflow).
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
		if tracing.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersOwnershipReadFailedMessage)
		return
	}

	summaries, edgeTruncated, err := h.hydrateBulkRepoSummaries(queryCtx, pageRepos)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, codeownersOwnershipReadFailedMessage)
		return
	}
	repoTruncated := truncated
	truncated = truncated || edgeTruncated

	body := map[string]any{
		"repositories": summaries,
		"count":        len(summaries),
		"limit":        limit,
		"truncated":    truncated,
		"filters":      buildBulkFilters(resolvedRepoIDs, hasRepoIDsFilter, ownerRef),
	}
	var nextArgs map[string]any
	if truncated && len(summaries) > 0 {
		nextArgs = map[string]any{
			"after_repository_id": summaries[len(summaries)-1].RepositoryID,
		}
		body["next_cursor"] = nextArgs
	}
	observedMore := repoTruncated || (edgeTruncated && len(summaries) < len(pageRepos))
	body["pagination"] = pagination.CursorLowerBoundScan(len(summaries), limit, afterRepoID != "", truncated, observedMore, nextArgs, "")
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved from the Phase 3 DECLARES_CODEOWNER graph edges across the bounded repository page using catch-all precedence",
	))
}

func (h *Handler) hydrateBulkRepoSummaries(
	ctx context.Context,
	pageRepos []bulkRepoEntry,
) ([]RepositoryOwnershipSummary, bool, error) {
	if len(pageRepos) == 0 {
		return []RepositoryOwnershipSummary{}, false, nil
	}
	repoIDs := make([]string, 0, len(pageRepos))
	nameByID := make(map[string]string, len(pageRepos))
	for _, entry := range pageRepos {
		repoIDs = append(repoIDs, entry.id)
		if entry.name != "" {
			nameByID[entry.id] = entry.name
		}
	}

	edgeRows, err := loadBulkCodeownersEdgesForRepos(ctx, h.Neo4j, repoIDs, codeownersBulkMaxEdgeLimit+1)
	if err != nil {
		return nil, false, err
	}

	effectiveRepos := pageRepos
	edgeTruncated := false
	firstRepoOverflow := false
	if len(edgeRows) > codeownersBulkMaxEdgeLimit {
		edgeTruncated = true
		cutRepoID := querycontract.StringVal(edgeRows[codeownersBulkMaxEdgeLimit], "repository_id")
		if cutRepoID == "" {
			for i := len(edgeRows) - 1; i >= 0; i-- {
				if id := querycontract.StringVal(edgeRows[i], "repository_id"); id != "" {
					cutRepoID = id
					break
				}
			}
		}
		if cutRepoID == "" {
			cutRepoID = pageRepos[0].id
		}
		edgeRows = edgeRows[:codeownersBulkMaxEdgeLimit]

		completeRepos := make([]bulkRepoEntry, 0, len(pageRepos))
		for _, entry := range pageRepos {
			if entry.id < cutRepoID {
				completeRepos = append(completeRepos, entry)
			}
		}
		if len(completeRepos) > 0 {
			effectiveRepos = completeRepos
		} else {
			effectiveRepos = pageRepos[:1]
			firstRepoOverflow = true
		}
		trace.SpanFromContext(ctx).AddEvent("codeowners.bulk_edge_cap_truncated", trace.WithAttributes(
			attribute.Int("eshu.codeowners.edge_cap", codeownersBulkMaxEdgeLimit),
			attribute.Int("eshu.codeowners.page_repos_requested", len(pageRepos)),
			attribute.Int("eshu.codeowners.page_repos_returned", len(effectiveRepos)),
			attribute.Bool("eshu.codeowners.first_repo_overflow", firstRepoOverflow),
		))
	}

	rowsByRepo := make(map[string][]OwnershipRow, len(effectiveRepos))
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

	summaries := make([]RepositoryOwnershipSummary, 0, len(effectiveRepos))
	for i, entry := range effectiveRepos {
		repoRows := rowsByRepo[entry.id]
		summary := SummarizeRules(repoRows)
		defaultOwners := summary.EffectiveDefaultOwners()
		if firstRepoOverflow && i == 0 {
			_, exactDefaults, resolveErr := resolveEffectiveRepositoryOwner(ctx, h.Neo4j, nil, entry.id)
			if resolveErr != nil {
				return nil, false, resolveErr
			}
			if len(exactDefaults) > 0 {
				defaultOwners = exactDefaults
			}
		}
		summaries = append(summaries, RepositoryOwnershipSummary{
			RepositoryID:       entry.id,
			RepositoryName:     nameByID[entry.id],
			DefaultOwners:      defaultOwners,
			PathOverrideOwners: summary.PathOverrideOwners,
			HasCodeowners:      summary.HasCodeowners,
			RuleCount:          len(repoRows),
		})
	}
	return summaries, edgeTruncated, nil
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
		"pagination":   pagination.CursorLowerBound(0, limit, false, false, nil, ""),
		"filters":      buildBulkFilters(repoIDs, repoIDs != nil, ownerRef),
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		codeownersOwnershipCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"no granted repositories matched the requested bulk CODEOWNERS filters",
	))
}
