// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"fmt"
	"sort"
	"strings"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/group"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// ImpactEvidenceSource is stamped on every AFFECTED_BY_IMAGE and
// AFFECTED_BY_WORKLOAD edge.
const ImpactEvidenceSource = "reducer/advisory-group/impact"

// ImpactImageMergeCypher MERGEs (ContainerImage)-[:AFFECTED_BY_IMAGE]->
// (AdvisoryGroup) for each exact digest. The group is seeked by its unique id
// and the image by its digest index; both are MATCHed, so an absent image or
// group writes nothing and fabricates no node.
const ImpactImageMergeCypher = `UNWIND $rows AS row
MATCH (g:AdvisoryGroup {id: $id})
MATCH (img:ContainerImage {digest: row.key})
MERGE (img)-[e:AFFECTED_BY_IMAGE]->(g)
ON CREATE SET e.evidence_source = $evidence_source`

// ImpactWorkloadMergeCypher MERGEs (Workload)-[:AFFECTED_BY_WORKLOAD]->
// (AdvisoryGroup) for each workload id, both endpoints MATCHed by unique id.
const ImpactWorkloadMergeCypher = `UNWIND $rows AS row
MATCH (g:AdvisoryGroup {id: $id})
MATCH (w:Workload {id: row.key})
MERGE (w)-[e:AFFECTED_BY_WORKLOAD]->(g)
ON CREATE SET e.evidence_source = $evidence_source`

// ImpactImageRetractCypher deletes the group's AFFECTED_BY_IMAGE edges from
// images outside the current digest set. The IN scans the bound $keep list,
// bounded by the group's own degree.
const ImpactImageRetractCypher = `MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_IMAGE]-(img:ContainerImage)
WHERE NOT img.digest IN $keep
DELETE e`

// ImpactWorkloadRetractCypher deletes the group's AFFECTED_BY_WORKLOAD edges
// from workloads outside the current workload set.
const ImpactWorkloadRetractCypher = `MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_WORKLOAD]-(w:Workload)
WHERE NOT w.id IN $keep
DELETE e`

// ReconcileAdvisoryGroupImpactEdges reconciles the group's direct image and
// workload links to group.ImageDigests and group.WorkloadIDs: merges, then a
// keep-list retract per type. The advisory group handler calls it only after
// ReconcileAdvisoryGroup wrote a group with membership; a group without
// membership is DETACH DELETEd by that reconcile, which removes these edges.
func (w *Writer) ReconcileAdvisoryGroupImpactEdges(ctx context.Context, group advisorygroup.Group) (advisorygroup.WriteStats, error) {
	if w == nil || w.executor == nil {
		return advisorygroup.WriteStats{}, fmt.Errorf("advisory group impact writer executor is required")
	}
	if strings.TrimSpace(group.ID) == "" {
		return advisorygroup.WriteStats{}, fmt.Errorf("advisory group id is required")
	}
	digests := sortedUnique(group.ImageDigests, advisorygroup.ExactImageDigest)
	workloads := sortedUnique(group.WorkloadIDs, func(string) bool { return true })

	var stmts []sourcecypher.Statement
	for _, part := range []struct {
		merge, retract, label string
		keys                  []string
	}{
		{ImpactImageMergeCypher, ImpactImageRetractCypher, "ContainerImage", digests},
		{ImpactWorkloadMergeCypher, ImpactWorkloadRetractCypher, "Workload", workloads},
	} {
		rows := make([]map[string]any, 0, len(part.keys))
		for _, key := range part.keys {
			rows = append(rows, map[string]any{"key": key})
		}
		for _, stmt := range w.batch(part.merge, rows, part.label, "impact_merge") {
			stmt.Parameters["id"] = group.ID
			stmt.Parameters["evidence_source"] = ImpactEvidenceSource
			stmts = append(stmts, stmt)
		}
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    part.retract,
			Parameters: map[string]any{
				"id": group.ID, "keep": part.keys,
				sourcecypher.StatementMetadataPhaseKey:       Phase,
				sourcecypher.StatementMetadataEntityLabelKey: part.label,
				sourcecypher.StatementMetadataSummaryKey:     fmt.Sprintf("label=%s keep=%d impact_retract", part.label, len(part.keys)),
			},
		})
	}

	collector := sourcecypher.NewFilteredWriteCountsCollector(
		sourcecypher.WriteCountsCollectorFromContext(ctx),
		func(sourcecypher.WriteCountEntry) bool { return true },
	)
	ctx = sourcecypher.WithWriteCountsCollector(ctx, collector)
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return advisorygroup.WriteStats{}, sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	stats := collectStats(collector)
	return advisorygroup.WriteStats{
		NodesCreated: stats.NodesCreated, NodesDeleted: stats.NodesDeleted,
		EdgesCreated: stats.EdgesCreated, EdgesDeleted: stats.EdgesDeleted, PropertiesSet: stats.PropertiesSet,
	}, nil
}

func sortedUnique(values []string, keep func(string) bool) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, v := range values {
		if v = strings.TrimSpace(v); v == "" || !keep(v) {
			continue
		}
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
