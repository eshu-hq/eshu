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

func (h *Handler) resolveBulkRepositorySelectors(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	rawSelectors []string,
	access querycontract.RepositoryAccessFilter,
) ([]string, bool) {
	seen := make(map[string]struct{}, len(rawSelectors))
	resolved := make([]string, 0, len(rawSelectors))
	addResolved := func(repoID string) {
		if repoID == "" {
			return
		}
		if access.Scoped() && !access.AllowsRepositoryID(repoID) {
			return
		}
		if _, dup := seen[repoID]; dup {
			return
		}
		seen[repoID] = struct{}{}
		resolved = append(resolved, repoID)
	}

	nonCanonical := make([]string, 0, len(rawSelectors))
	for _, rawSel := range rawSelectors {
		sel := strings.TrimSpace(rawSel)
		if sel == "" {
			continue
		}
		if selector.LooksCanonicalRepositoryID(sel) {
			addResolved(sel)
			continue
		}
		nonCanonical = append(nonCanonical, sel)
	}

	if len(nonCanonical) > 0 {
		unresolvedForGraph := nonCanonical
		if h.Content != nil {
			entries, err := h.Content.ListRepositories(ctx)
			if err != nil {
				lookupErr := selector.LookupError{Err: fmt.Errorf("list repositories: %w", err)}
				h.writeBulkSelectorError(w, r, lookupErr)
				return nil, false
			}
			entries = access.FilterCatalogEntries(entries)
			unresolvedForGraph = make([]string, 0, len(nonCanonical))
			for _, sel := range nonCanonical {
				matches := selector.CatalogMatches(entries, sel)
				switch len(matches) {
				case 0:
					unresolvedForGraph = append(unresolvedForGraph, sel)
				case 1:
					addResolved(matches[0].RepoID)
				default:
					selector.WriteAmbiguousError(w, r, selector.AmbiguousError{Selector: sel, Matches: matches}, codeownersOwnershipCapability)
					return nil, false
				}
			}
		}

		if len(unresolvedForGraph) > 0 && h.Neo4j != nil && !access.Empty() {
			rows, err := loadBulkRepositorySelectorsFromGraph(ctx, h.Neo4j, unresolvedForGraph, access)
			if err != nil {
				lookupErr := selector.LookupError{Err: err}
				h.writeBulkSelectorError(w, r, lookupErr)
				return nil, false
			}
			graphEntries := make([]querycontract.RepositoryCatalogEntry, 0, len(rows))
			for _, row := range rows {
				id := querycontract.StringVal(row, "id")
				if id == "" {
					continue
				}
				if access.Scoped() && !access.AllowsRepositoryID(id) {
					continue
				}
				graphEntries = append(graphEntries, querycontract.RepositoryCatalogEntry{
					ID:        id,
					Name:      querycontract.StringVal(row, "name"),
					Path:      querycontract.StringVal(row, "path"),
					LocalPath: querycontract.StringVal(row, "local_path"),
					RemoteURL: querycontract.StringVal(row, "remote_url"),
					RepoSlug:  querycontract.StringVal(row, "repo_slug"),
				})
			}
			for _, sel := range unresolvedForGraph {
				matches := selector.CatalogMatches(graphEntries, sel)
				switch len(matches) {
				case 0:
					// Fail closed without leaking whether an ungranted or unknown
					// repository exists in bulk mode.
				case 1:
					addResolved(matches[0].RepoID)
				default:
					selector.WriteAmbiguousError(w, r, selector.AmbiguousError{Selector: sel, Matches: matches}, codeownersOwnershipCapability)
					return nil, false
				}
			}
		}
	}

	slices.Sort(resolved)
	return resolved, true
}

func (h *Handler) writeBulkSelectorError(w http.ResponseWriter, r *http.Request, err error) {
	if querycontract.WriteGraphReadError(w, r, err, codeownersOwnershipCapability) {
		return
	}
	if selector.WriteLookupFailure(w, r, err) {
		return
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, selector.LookupFailureMessage)
}

func loadBulkRepositorySelectorsFromGraph(
	ctx context.Context,
	graph querycontract.GraphQuery,
	selectors []string,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	cypher, params := bulkRepositorySelectorsCypher(selectors, access, codeownersBulkMaxSelectorRows)
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("query graph repository selectors: %w", err)
	}
	return rows, nil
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
