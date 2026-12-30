// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

// Neo4jWorkloadSiblingLookup reads every Workload node sharing one of the
// given bare names so the workload materializer can pair cross-repository
// SAME_NAME edges in Go (#5385 section 1.3). The read anchors on the
// workload_name index (probe P2: NodeIndexSeek on pinned Neo4j).
type Neo4jWorkloadSiblingLookup struct {
	Reader readport.GraphQuery
}

// ListWorkloadSiblings returns every materialized Workload node whose bare name
// appears in names.
func (l Neo4jWorkloadSiblingLookup) ListWorkloadSiblings(
	ctx context.Context,
	names []string,
) ([]workload.WorkloadSibling, error) {
	if l.Reader == nil || len(names) == 0 {
		return nil, nil
	}
	rows, err := l.Reader.Run(ctx, `
		MATCH (o:Workload)
		WHERE o.name IN $names
		RETURN o.id AS id, o.name AS name, o.repo_id AS repo_id
	`, map[string]any{"names": names})
	if err != nil {
		return nil, err
	}
	siblings := make([]workload.WorkloadSibling, 0, len(rows))
	for _, row := range rows {
		sibling := workload.WorkloadSibling{
			ID:     readport.StringVal(row, "id"),
			Name:   readport.StringVal(row, "name"),
			RepoID: readport.StringVal(row, "repo_id"),
		}
		if sibling.ID == "" || sibling.Name == "" || sibling.RepoID == "" {
			continue
		}
		siblings = append(siblings, sibling)
	}
	return siblings, nil
}
