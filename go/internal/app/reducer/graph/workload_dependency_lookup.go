// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

// Neo4jWorkloadDependencyLookup queries Neo4j for repository dependency edges
// and workloads defined by repositories.
type Neo4jWorkloadDependencyLookup struct {
	Reader readport.GraphQuery
}

// ListRepoDependencyEdges returns incoming and outgoing repository DEPENDS_ON
// edges anchored on repoIDs.
func (l Neo4jWorkloadDependencyLookup) ListRepoDependencyEdges(
	ctx context.Context,
	repoIDs []string,
) ([]workload.RepoDependencyEdge, error) {
	if l.Reader == nil || len(repoIDs) == 0 {
		return nil, nil
	}

	// NornicDB can discard later top-level UNION branches when the first branch
	// is empty. Keep both anchored directions inside a CALL subquery so a target
	// with incoming-only dependencies still returns its source edges.
	rows, err := l.Reader.Run(ctx, `
		CALL {
			UNWIND $repo_ids AS repo_id
			MATCH (source:Repository {id: repo_id})-[:DEPENDS_ON]->(target:Repository)
			RETURN DISTINCT source.id AS source_repo_id, target.id AS target_repo_id
			UNION
			UNWIND $repo_ids AS repo_id
			MATCH (source:Repository)-[:DEPENDS_ON]->(target:Repository {id: repo_id})
			RETURN DISTINCT source.id AS source_repo_id, target.id AS target_repo_id
		}
		RETURN source_repo_id, target_repo_id
	`, map[string]any{"repo_ids": repoIDs})
	if err != nil {
		return nil, err
	}

	edges := make([]workload.RepoDependencyEdge, 0, len(rows))
	for _, row := range rows {
		sourceRepoID := readport.StringVal(row, "source_repo_id")
		targetRepoID := readport.StringVal(row, "target_repo_id")
		if sourceRepoID == "" || targetRepoID == "" {
			continue
		}
		edges = append(edges, workload.RepoDependencyEdge{
			SourceRepoID: sourceRepoID,
			TargetRepoID: targetRepoID,
		})
	}
	return edges, nil
}

// ListRepoWorkloads returns distinct repository-to-workload DEFINES pairs for
// repoIDs.
func (l Neo4jWorkloadDependencyLookup) ListRepoWorkloads(
	ctx context.Context,
	repoIDs []string,
) ([]workload.RepoWorkload, error) {
	if l.Reader == nil || len(repoIDs) == 0 {
		return nil, nil
	}

	rows, err := l.Reader.Run(ctx, `
		MATCH (repo:Repository)-[:DEFINES]->(workload:Workload)
		WHERE repo.id IN $repo_ids
		RETURN DISTINCT repo.id AS repo_id, workload.id AS workload_id
	`, map[string]any{"repo_ids": repoIDs})
	if err != nil {
		return nil, err
	}

	workloads := make([]workload.RepoWorkload, 0, len(rows))
	for _, row := range rows {
		repoID := readport.StringVal(row, "repo_id")
		workloadID := readport.StringVal(row, "workload_id")
		if repoID == "" || workloadID == "" {
			continue
		}
		workloads = append(workloads, workload.RepoWorkload{
			RepoID:     repoID,
			WorkloadID: workloadID,
		})
	}
	return workloads, nil
}

// ListWorkloadDependencyEdges checks whether the workload dependency retract
// path has any current graph truth to remove for the requested repositories.
func (l Neo4jWorkloadDependencyLookup) ListWorkloadDependencyEdges(
	ctx context.Context,
	repoIDs []string,
	evidenceSource string,
) ([]workload.ExistingWorkloadDependencyEdge, error) {
	if l.Reader == nil || len(repoIDs) == 0 {
		return nil, nil
	}

	rows, err := l.Reader.Run(ctx, `
		MATCH (source:Workload)-[rel:DEPENDS_ON]->(target:Workload)
		WHERE source.repo_id IN $repo_ids
		  AND rel.evidence_source = $evidence_source
		RETURN DISTINCT source.repo_id AS repo_id
	`, map[string]any{
		"repo_ids":        repoIDs,
		"evidence_source": evidenceSource,
	})
	if err != nil {
		return nil, err
	}

	edges := make([]workload.ExistingWorkloadDependencyEdge, 0, len(rows))
	for _, row := range rows {
		repoID := readport.StringVal(row, "repo_id")
		if repoID == "" {
			continue
		}
		edges = append(edges, workload.ExistingWorkloadDependencyEdge{
			RepoID: repoID,
		})
	}
	return edges, nil
}
