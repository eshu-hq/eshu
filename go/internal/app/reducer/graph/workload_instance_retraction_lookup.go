// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

// neo4jWorkloadInstanceRetractionLookup reads existing WorkloadInstance nodes
// so workload materialization can retract ids superseded by the current
// generation's projection (#5473: environment-alias canonicalization changes
// the durable instance id for repos whose overlay used a pre-canonical alias
// or non-canonical case).
type Neo4jWorkloadInstanceRetractionLookup struct {
	Reader readport.GraphQuery
}

// ListWorkloadInstances returns the WorkloadInstance nodes owned by repoIDs and
// tagged with evidenceSource. It anchors on the workload_instance_repo_id index
// (graph/schema_tables.go: CREATE INDEX workload_instance_repo_id ... FOR
// (i:WorkloadInstance) ON (i.repo_id)), matching the same repo_id-scoped read
// path GraphServiceRuntimeInstanceLoader and Neo4jWorkloadDependencyLookup use.
func (l Neo4jWorkloadInstanceRetractionLookup) ListWorkloadInstances(
	ctx context.Context,
	repoIDs []string,
	evidenceSource string,
) ([]workload.ExistingWorkloadInstance, error) {
	if l.Reader == nil || len(repoIDs) == 0 {
		return nil, nil
	}

	// The UNWIND binding is named requested_repo_id, never repo_id: issue
	// #6786 shape X9 is an UNWIND variable name that equals a RETURN alias,
	// with a MATCH in between. On NornicDB v1.3.3 that collision makes the
	// first RETURN column come back named after the first UNWIND value
	// (e.g. the literal key "'r1'") instead of "repo_id", so
	// readport.StringVal(row, "repo_id") below always reads "" and every row
	// is silently dropped -- ListWorkloadInstances returned nothing on
	// NornicDB and stale WorkloadInstance nodes were never retracted. Do
	// not rename the RETURN alias back to match the UNWIND binding; the
	// distinct name is the fix.
	rows, err := l.Reader.Run(ctx, `
		UNWIND $repo_ids AS requested_repo_id
		MATCH (i:WorkloadInstance {repo_id: requested_repo_id})
		WHERE i.evidence_source = $evidence_source
		RETURN DISTINCT i.repo_id AS repo_id, i.id AS instance_id
	`, map[string]any{
		"repo_ids":        repoIDs,
		"evidence_source": evidenceSource,
	})
	if err != nil {
		return nil, err
	}

	instances := make([]workload.ExistingWorkloadInstance, 0, len(rows))
	for _, row := range rows {
		repoID := readport.StringVal(row, "repo_id")
		instanceID := readport.StringVal(row, "instance_id")
		if repoID == "" || instanceID == "" {
			continue
		}
		instances = append(instances, workload.ExistingWorkloadInstance{
			RepoID:     repoID,
			InstanceID: instanceID,
		})
	}
	return instances, nil
}
