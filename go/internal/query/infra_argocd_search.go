// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const infraSearchMaxOffset = 10000

const argoCDCategoryProjection = `
	RETURN coalesce(n.id, '') as id, coalesce(n.name, '') as name, labels(n) as labels,
	       coalesce(n.kind, '') as kind, coalesce(n.provider, '') as provider,
	       coalesce(n.source_system, '') as source_system,
	       coalesce(n.environment, '') as environment,
	       coalesce(n.source, n.source_system, '') as source,
	       coalesce(n.config_path, '') as config_path,
	       coalesce(n.resource_type, n.data_type, '') as resource_type,
	       coalesce(n.resource_service, n.service_kind, '') as resource_service,
	       coalesce(n.resource_category, '') as resource_category,
	       coalesce(n.resource_id, '') as resource_id, coalesce(n.arn, '') as arn,
	       coalesce(n.account_id, '') as account_id, coalesce(n.region, '') as region,
	       coalesce(n.service_kind, '') as service_kind
	ORDER BY n.name, n.id, n.config_path
	LIMIT $limit
`

func isArgoCDCategoryOnly(
	query string,
	kind string,
	category string,
	provider string,
	environment string,
	resourceService string,
	resourceCategory string,
) bool {
	if !strings.EqualFold(category, "argocd") {
		return false
	}
	return query == "" && kind == "" && provider == "" && environment == "" &&
		resourceService == "" && resourceCategory == ""
}

// searchArgoCDCategoryRows avoids NornicDB's full-node scan for an OR across
// the two Argo CD labels. The reads are sequential and independently bounded;
// the second excludes dual-labeled nodes so the merged row set matches one
// broad MATCH. Fetching limit rows from each label is sufficient to select the
// first global limit rows after the deterministic merge.
//
// The scope predicate follows the same dialect split as the main search
// (#7215): a scoped caller on Neo4j gets the list-EXISTS predicate over
// $scope_grants applied per label, so the statement text does not grow with the
// grant count; every other backend keeps the SHAPE-A inline-map clause byte for
// byte. The predicate is applied per label, not hoisted, because each read is
// already a single-label MATCH with no UNION to hoist across.
func (h *InfraHandler) searchArgoCDCategoryRows(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	limit int,
) ([]map[string]any, error) {
	type labelRead struct {
		label      string
		extraWhere string
	}
	reads := []labelRead{
		{label: "ArgoCDApplication"},
		{label: "ArgoCDApplicationSet", extraWhere: " AND NOT n:ArgoCDApplication"},
	}
	neo4jScoped := h.scopeUsesNeo4jDialect(access)
	params := map[string]any{"limit": limit}
	if neo4jScoped {
		bindInfraNeo4jScopeParams(params, access)
	} else {
		access.GraphParams(params)
	}
	rows := make([]map[string]any, 0, limit*len(reads))
	for _, read := range reads {
		scopeClause := infraSearchScopeClause(access)
		if neo4jScoped {
			scopeClause = " AND " + infraResourceScopeListPredicate("n")
		}
		cypher := "MATCH (n:" + read.label + ")\nWHERE true" +
			read.extraWhere + scopeClause + argoCDCategoryProjection
		labelRows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			return nil, fmt.Errorf("search %s resources: %w", read.label, err)
		}
		rows = append(rows, labelRows...)
	}
	sort.SliceStable(rows, func(left int, right int) bool {
		return infraSearchRowSortKey(rows[left]) < infraSearchRowSortKey(rows[right])
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func infraSearchRowSortKey(row map[string]any) string {
	return strings.Join([]string{
		StringVal(row, "name"),
		StringVal(row, "id"),
		StringVal(row, "config_path"),
		strings.Join(StringSliceVal(row, "labels"), "\x00"),
	}, "\x00")
}

func (h *InfraHandler) searchArgoCDCategoryRowsWithOffset(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	limit int,
	offset int,
) ([]map[string]any, error) {
	if offset <= 0 {
		return h.searchArgoCDCategoryRows(ctx, access, limit)
	}
	rows, err := h.searchArgoCDCategoryRows(ctx, access, offset+limit)
	if err != nil || offset >= len(rows) {
		return nil, err
	}
	return rows[offset:], nil
}

func infraSearchOffsetClause(offset int) string {
	if offset <= 0 {
		return ""
	}
	return "\n\t\tSKIP $offset"
}

func validateInfraSearchPage(limit, offset int) (int, error) {
	if limit < 0 {
		return 0, fmt.Errorf("limit must be >= 0")
	}
	if err := validateInfraSearchOffset(offset); err != nil {
		return 0, err
	}
	if limit <= 0 {
		return 50, nil
	}
	if limit > infraSearchMaxLimit {
		return infraSearchMaxLimit, nil
	}
	return limit, nil
}

func validateInfraSearchOffset(offset int) error {
	if offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	if offset > infraSearchMaxOffset {
		return fmt.Errorf("offset must be <= %d", infraSearchMaxOffset)
	}
	return nil
}

func buildInfraSearchResponse(results []map[string]any, limit, offset int, truncated bool) map[string]any {
	page := pagination.OffsetLowerBound(len(results), limit, offset, truncated, "")
	var nextOffset any
	if truncated && len(results) > 0 && offset+len(results) <= infraSearchMaxOffset {
		nextOffset = offset + len(results)
	} else if offset+len(results) > infraSearchMaxOffset {
		page.NextArgs = nil
	}
	return map[string]any{
		"results":     results,
		"count":       len(results),
		"limit":       limit,
		"offset":      offset,
		"truncated":   truncated,
		"next_offset": nextOffset,
		"pagination":  page,
	}
}
