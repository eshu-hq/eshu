// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
)

type codeownersHydration struct {
	summary   codeowners.RuleSummary
	meta      repoMetadata
	truncated bool
}

func (h *Handler) loadRepositorySelectors(
	ctx context.Context,
	selectors []string,
	access querycontract.RepositoryAccessFilter,
) (map[string][]selector.AmbiguousCandidate, map[string]repoMetadata, error) {
	if len(selectors) == 0 {
		return nil, map[string]repoMetadata{}, nil
	}

	var entries []querycontract.RepositoryCatalogEntry
	if h.Content != nil {
		catalogEntries, err := h.Content.ListRepositories(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("list repositories: %w", err)
		}
		entries = access.FilterCatalogEntries(catalogEntries)
	} else if h.Neo4j != nil {
		cypher, params := BatchRepositorySelectorsCypher(selectors, access, repositorySelectorRowLimit)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return nil, nil, fmt.Errorf("query graph repository selectors: %w", err)
		}
		entries = make([]querycontract.RepositoryCatalogEntry, 0, len(rows))
		for _, row := range rows {
			id := querycontract.StringVal(row, "id")
			if id == "" {
				continue
			}
			if access.Scoped() && !access.AllowsRepositoryID(id) {
				continue
			}
			entries = append(entries, querycontract.RepositoryCatalogEntry{
				ID:        id,
				Name:      querycontract.StringVal(row, "name"),
				Path:      querycontract.StringVal(row, "path"),
				LocalPath: querycontract.StringVal(row, "local_path"),
				RemoteURL: querycontract.StringVal(row, "remote_url"),
				RepoSlug:  querycontract.StringVal(row, "repo_slug"),
			})
		}
	}

	metaByID := make(map[string]repoMetadata, len(entries))
	for _, entry := range entries {
		if entry.ID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(entry.ID) {
			continue
		}
		metaByID[entry.ID] = repoMetadata{
			id:        entry.ID,
			name:      entry.Name,
			repoSlug:  entry.RepoSlug,
			remoteURL: entry.RemoteURL,
		}
	}

	matchesBySelector := make(map[string][]selector.AmbiguousCandidate, len(selectors))
	for _, sel := range selectors {
		matches := selector.CatalogMatches(entries, sel)
		if len(matches) > 0 {
			matchesBySelector[sel] = matches
		}
	}
	return matchesBySelector, metaByID, nil
}

func (h *Handler) loadServiceCatalogCorrelations(
	ctx context.Context,
	entityKeys []string,
	candidateRepoIDs []string,
	access querycontract.RepositoryAccessFilter,
) (map[string][]querycontract.ServiceCatalogCorrelationRow, map[string]querycontract.ServiceCatalogCorrelationRow, error) {
	if h.Correlations == nil || (len(entityKeys) == 0 && len(candidateRepoIDs) == 0) {
		return map[string][]querycontract.ServiceCatalogCorrelationRow{}, map[string]querycontract.ServiceCatalogCorrelationRow{}, nil
	}

	var allowedRepoIDs, allowedScopeIDs []string
	if access.Scoped() {
		allowedRepoIDs = access.AllowedRepositoryIDs
		allowedScopeIDs = access.AllowedScopeIDs
	}

	var (
		rows []querycontract.ServiceCatalogCorrelationRow
		err  error
	)
	if batchReader, ok := h.Correlations.(ServiceCatalogBatchReader); ok {
		rows, err = batchReader.ListServiceCatalogCorrelationsBatch(
			ctx,
			entityKeys,
			candidateRepoIDs,
			allowedRepoIDs,
			allowedScopeIDs,
			querycontract.ServiceCatalogCorrelationMaxLimit,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("list service catalog correlations batch: %w", err)
		}
	} else {
		filterRepoIDs := candidateRepoIDs
		if len(filterRepoIDs) == 0 && access.Scoped() {
			filterRepoIDs = allowedRepoIDs
		}
		if len(filterRepoIDs) > 0 {
			rows, err = h.Correlations.ListServiceCatalogCorrelations(ctx, querycontract.ServiceCatalogCorrelationFilter{
				AllowedRepositoryIDs: filterRepoIDs,
				AllowedScopeIDs:      allowedScopeIDs,
				Limit:                querycontract.ServiceCatalogCorrelationMaxLimit,
			})
			if err != nil {
				return nil, nil, fmt.Errorf("list service catalog correlations: %w", err)
			}
		}
	}

	byKey := make(map[string][]querycontract.ServiceCatalogCorrelationRow)
	byRepo := make(map[string]querycontract.ServiceCatalogCorrelationRow)
	for _, row := range rows {
		if row.RepositoryID == "" {
			continue
		}
		// Enforce scoped grant filter in Go BEFORE ambiguity and hydration.
		if access.Scoped() && !access.AllowsRepositoryID(row.RepositoryID) {
			continue
		}
		if row.OwnerRef != "" && (row.Outcome == "exact" || row.Outcome == "derived") {
			if _, exists := byRepo[row.RepositoryID]; !exists {
				byRepo[row.RepositoryID] = row
			}
		}
		addKey := func(k string) {
			if k != "" {
				byKey[k] = append(byKey[k], row)
			}
		}
		addKey(row.EntityRef)
		addKey(row.DisplayName)
		addKey(row.ServiceID)
		addKey(row.WorkloadID)
	}
	return byKey, byRepo, nil
}

func (h *Handler) hydrateCodeowners(
	ctx context.Context,
	repoIDs []string,
) (map[string]codeownersHydration, error) {
	if len(repoIDs) == 0 || h.Neo4j == nil {
		return map[string]codeownersHydration{}, nil
	}
	sortedIDs := append([]string(nil), repoIDs...)
	slices.Sort(sortedIDs)
	sortedIDs = slices.Compact(sortedIDs)

	cypher, params := HydrateRepositoriesCodeownersCypher(sortedIDs, codeownersHydrationEdgeCap+1)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("hydrate repository codeowners: %w", err)
	}

	cutRepoID := ""
	if len(rows) > codeownersHydrationEdgeCap {
		cutRepoID = querycontract.StringVal(rows[codeownersHydrationEdgeCap], "repository_id")
		if cutRepoID == "" {
			cutRepoID = sortedIDs[0]
		}
		rows = rows[:codeownersHydrationEdgeCap]
		trace.SpanFromContext(ctx).AddEvent("ownership.codeowners_edge_cap_truncated", trace.WithAttributes(
			attribute.Int("eshu.ownership.codeowners_edge_cap", codeownersHydrationEdgeCap),
			attribute.Int("eshu.ownership.repos_requested", len(sortedIDs)),
		))
	}

	metaByID := make(map[string]repoMetadata, len(sortedIDs))
	rulesByID := make(map[string][]codeowners.OwnershipRow, len(sortedIDs))
	for _, row := range rows {
		repoID := querycontract.StringVal(row, "repository_id")
		if repoID == "" {
			continue
		}
		if _, exists := metaByID[repoID]; !exists {
			metaByID[repoID] = repoMetadata{
				id:        repoID,
				name:      querycontract.StringVal(row, "repository_name"),
				repoSlug:  querycontract.StringVal(row, "repo_slug"),
				remoteURL: querycontract.StringVal(row, "remote_url"),
			}
		}
		pattern := querycontract.StringVal(row, "pattern")
		sourcePath := querycontract.StringVal(row, "source_path")
		ownerRef := querycontract.StringVal(row, "owner_ref")
		if pattern == "" || sourcePath == "" || ownerRef == "" {
			continue
		}
		rulesByID[repoID] = append(rulesByID[repoID], codeowners.OwnershipRow{
			Pattern:    pattern,
			SourcePath: sourcePath,
			OrderIndex: querycontract.IntVal(row, "order_index"),
			OwnerRef:   ownerRef,
		})
	}

	out := make(map[string]codeownersHydration, len(sortedIDs))
	for _, repoID := range sortedIDs {
		truncated := cutRepoID != "" && repoID >= cutRepoID
		var summary codeowners.RuleSummary
		if truncated {
			summary = codeowners.RuleSummary{
				DefaultCodeowners:  []string{},
				PathOverrideOwners: []codeowners.PathOverrideRow{},
				HasCodeowners:      len(rulesByID[repoID]) > 0,
			}
		} else {
			summary = codeowners.SummarizeRules(rulesByID[repoID])
		}
		out[repoID] = codeownersHydration{
			summary:   summary,
			meta:      metaByID[repoID],
			truncated: truncated,
		}
	}
	return out, nil
}
