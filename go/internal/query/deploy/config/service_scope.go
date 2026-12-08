// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

var errGraphUnavailable = errors.New("authoritative graph is unavailable")

// resolveServiceRepositories resolves service_id / service_name to admitted
// repository IDs via (w:Workload)<-[:DEFINES]-(r:Repository) and w.repo_id,
// keeping only repositories permitted by access.
func (h *Handler) resolveServiceRepositories(
	ctx context.Context,
	serviceID string,
	serviceName string,
	access querycontract.RepositoryAccessFilter,
) ([]string, error) {
	if h == nil || h.Neo4j == nil {
		return nil, errGraphUnavailable
	}

	params := access.GraphParams(map[string]any{
		"limit": querycontract.WorkloadSelectorCandidateBound + 1,
	})
	var baseWhere string
	switch {
	case serviceID != "" && serviceName != "":
		baseWhere = "w.id = $service_id AND w.name = $service_name"
		params["service_id"] = serviceID
		params["service_name"] = serviceName
	case serviceID != "":
		baseWhere = "w.id = $service_id"
		params["service_id"] = serviceID
	default:
		baseWhere = "w.name = $service_name"
		params["service_name"] = serviceName
	}

	// Keep the WHERE clause single-line (NornicDB v1.3.3 safety) and push grants inline.
	whereClause := baseWhere
	if access.Scoped() {
		whereClause = "(" + baseWhere + ") AND " + querycontract.WorkloadScopePredicate("w", access)
	}

	cypher := fmt.Sprintf(`MATCH (w:Workload) WHERE %s
OPTIONAL MATCH (dr:Repository)-[:DEFINES]->(w)
RETURN w.id AS id, w.repo_id AS repo_id, collect(DISTINCT dr.id) AS defining
ORDER BY w.id
LIMIT $limit`, whereClause)

	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	if len(rows) > querycontract.WorkloadSelectorCandidateBound {
		return nil, querycontract.ErrWorkloadSelectorCandidatesExceedBound
	}

	seen := make(map[string]struct{})
	out := make([]string, 0)
	addRepo := func(id string) {
		if id == "" || !access.AllowsRepositoryID(id) {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	for _, row := range rows {
		addRepo(querycontract.StringVal(row, "repo_id"))
		for _, id := range querycontract.StringSliceVal(row, "defining") {
			addRepo(id)
		}
	}
	sort.Strings(out)
	return out, nil
}
