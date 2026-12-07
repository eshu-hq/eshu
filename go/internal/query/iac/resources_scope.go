// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Scoped-token authorization for the current, graph-hydrated IaC browse read
// (GET /api/v0/iac/resources).
//
// The current-inventory Postgres read applies repository and ingestion-scope
// grants before search, counts, facets, keyset pagination, or graph hydration.
// The graph therefore receives only the already-authorized candidate uids and
// never sees grant arrays.
//
// Fail-closed semantics:
//
//   - A fact whose `repo_id` and scope are not granted matches nothing, so
//     counts, facets, the limit+1 truncation flag, and the keyset cursor are all
//     computed over only granted current rows.
//   - An empty-grant scoped token (granted neither a repository nor an ingestion
//     scope) is short-circuited before any graph read and returns a bounded empty
//     page, so it never touches the authoritative graph.
//
// Shared, admin, and local callers use the same CTE with its authorization
// predicate disabled; every caller still carries the active-generation and
// tombstone predicates owned by the current inventory contract.

// writeIaCResourceEmptyPage writes the bounded empty IaC resource list page for
// an empty-grant scoped token. It mirrors the success-shape of listResources
// (kind, empty resources, zero count, the requested limit, not truncated, no
// next_cursor) so an empty grant is indistinguishable from a normal empty
// result and discloses nothing, while skipping the authoritative graph read.
func writeIaCResourceEmptyPage(
	w http.ResponseWriter,
	r *http.Request,
	profile querycontract.QueryProfile,
	kind resourceKind,
	limit int,
) {
	body := map[string]any{
		"kind":      string(kind),
		"resources": []resourceRow{},
		"count":     0,
		"limit":     limit,
		"truncated": false,
	}
	if querycontract.QueryParam(r, "include_facets") == "true" {
		if isExtendedSummaryKind(kind) {
			body["summary"] = newExtendedIaCInventorySummary(inventoryFacetLimit)
		} else {
			body["summary"] = newIaCInventorySummary(inventoryFacetLimit)
		}
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		profile,
		ResourcesCapability,
		querycontract.TruthBasisHybrid,
		"empty caller-authorized current IaC inventory; no graph hydration required",
	))
}

const maxStateResourceRepoFallbackBatches = 25

func allowsStateResourceRepositoryQuery(access querycontract.RepositoryAccessFilter, repository string) bool {
	if !access.Scoped() {
		return true
	}
	trimmed := strings.TrimSpace(repository)
	if trimmed == "" {
		return true
	}
	return access.AllowsRepositoryID(trimmed)
}

func filterStateResourcesByGraphRepository(
	ctx context.Context,
	store InventoryStore,
	graph querycontract.GraphQuery,
	query string,
	filter resourceFilter,
	access querycontract.RepositoryAccessFilter,
	targetCount int,
) ([]InventoryCandidate, bool, error) {
	if targetCount <= 0 {
		return nil, false, nil
	}
	noRepoFilter := filter
	noRepoFilter.Repository = ""
	batchLimit := resourcesMaxLimit + 1
	var matched []InventoryCandidate

	for batch := 0; batch < maxStateResourceRepoFallbackBatches; batch++ {
		noRepoFilter.Limit = batchLimit
		candidates, err := searchActiveIaCInventory(ctx, store, resourceKindStateResource, query, noRepoFilter, access)
		if err != nil {
			return nil, false, err
		}
		if len(candidates) == 0 {
			break
		}
		batchFilter := noRepoFilter
		batchFilter.Limit = len(candidates)
		batchFilter.CandidateIDs = make([]string, 0, len(candidates))
		for _, c := range candidates {
			batchFilter.CandidateIDs = append(batchFilter.CandidateIDs, c.ID)
		}
		cypher, params := buildIaCResourceQuery(batchFilter)
		rows, err := graph.Run(ctx, cypher, params)
		if err != nil {
			return nil, true, err
		}
		if !searchHydrationMatches(candidates, rows) {
			return nil, true, errIaCResourcesMismatch
		}
		batchRows := make([]resourceRow, 0, len(rows))
		for _, row := range rows {
			batchRows = append(batchRows, resourceRowFromGraph(resourceKindStateResource, row))
		}
		if err := hydrateMissingStateResourceRepos(ctx, graph, batchRows, access); err != nil {
			return nil, true, err
		}
		repoByUID := make(map[string]string, len(batchRows))
		for _, r := range batchRows {
			repoByUID[r.ID] = r.RepoID
		}
		for _, c := range candidates {
			if repoByUID[c.ID] == filter.Repository {
				matched = append(matched, c)
				if len(matched) >= targetCount {
					return matched, false, nil
				}
			}
		}
		if len(candidates) < batchLimit {
			break
		}
		last := candidates[len(candidates)-1]
		noRepoFilter.AfterName = last.Name
		noRepoFilter.AfterID = last.ID
	}
	return matched, false, nil
}

func hydrateMissingStateResourceRepos(
	ctx context.Context,
	graph querycontract.GraphQuery,
	results []resourceRow,
	access querycontract.RepositoryAccessFilter,
) error {
	if len(results) == 0 {
		return nil
	}
	if access.Scoped() {
		for i := range results {
			if results[i].RepoID != "" && !access.AllowsRepositoryID(results[i].RepoID) {
				results[i].RepoID = ""
			}
		}
	}
	if graph == nil {
		return nil
	}
	var missingUIDs []string
	seen := map[string]struct{}{}
	for _, r := range results {
		if r.RepoID != "" || r.ID == "" {
			continue
		}
		if _, dup := seen[r.ID]; dup {
			continue
		}
		seen[r.ID] = struct{}{}
		missingUIDs = append(missingUIDs, r.ID)
	}
	if len(missingUIDs) == 0 {
		return nil
	}
	params := map[string]any{
		"uids":  missingUIDs,
		"limit": len(missingUIDs),
	}
	scopedPredicate := ""
	if access.Scoped() {
		allowedRepoIDs := access.RepositorySearchIDs()
		if len(allowedRepoIDs) == 0 {
			return nil
		}
		scopedPredicate = " AND c.repo_id IN $allowed_repo_ids"
		params["allowed_repo_ids"] = allowedRepoIDs
	}
	cypher := "MATCH (c:TerraformResource)-[:MATCHES_STATE]->(s:TerraformStateResource)" +
		" WHERE s.uid IN $uids AND c.repo_id IS NOT NULL AND c.repo_id <> ''" +
		scopedPredicate +
		" RETURN s.uid AS uid, min(c.repo_id) AS repo_id" +
		" ORDER BY uid" +
		" LIMIT $limit"
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return err
	}
	repoByUID := make(map[string]string, len(rows))
	for _, row := range rows {
		uid := querycontract.StringVal(row, "uid")
		repoID := querycontract.StringVal(row, "repo_id")
		if uid == "" || repoID == "" {
			continue
		}
		if access.Scoped() && !access.AllowsRepositoryID(repoID) {
			continue
		}
		if existing, exists := repoByUID[uid]; !exists || repoID < existing {
			repoByUID[uid] = repoID
		}
	}
	for i := range results {
		if results[i].RepoID == "" {
			if repoID := repoByUID[results[i].ID]; repoID != "" {
				results[i].RepoID = repoID
			}
		}
	}
	return nil
}

func resolveIaCResourceCandidates(
	ctx context.Context,
	inv InventoryStore,
	graph querycontract.GraphQuery,
	kind resourceKind,
	query string,
	filter resourceFilter,
	access querycontract.RepositoryAccessFilter,
	limitPlusOne int,
) ([]InventoryCandidate, string, string, error) {
	if kind == resourceKindStateResource && !allowsStateResourceRepositoryQuery(access, filter.Repository) {
		return nil, "", "", nil
	}
	candidates, err := searchActiveIaCInventory(ctx, inv, kind, query, filter, access)
	if err != nil {
		return nil, "inventory_search_error", iacResourcesSearchFailedMessage, err
	}
	if kind == resourceKindStateResource && filter.Repository != "" && len(candidates) == 0 {
		var graphFailed bool
		candidates, graphFailed, err = filterStateResourcesByGraphRepository(ctx, inv, graph, query, filter, access, limitPlusOne)
		if err != nil {
			if graphFailed {
				return nil, "graph_error", iacResourcesGraphFailedMessage, err
			}
			return nil, "inventory_search_error", iacResourcesSearchFailedMessage, err
		}
	}
	return candidates, "", "", nil
}
