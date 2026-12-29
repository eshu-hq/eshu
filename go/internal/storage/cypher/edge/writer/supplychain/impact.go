// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"fmt"
	"sort"
	"strings"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/contract/model/advisory"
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

// ImpactImageIndexMergeCypher is ImpactImageMergeCypher for a multi-arch
// :ContainerImageIndex, seeked by the container_image_index_digest index.
const ImpactImageIndexMergeCypher = `UNWIND $rows AS row
MATCH (g:AdvisoryGroup {id: $id})
MATCH (img:ContainerImageIndex {digest: row.key})
MERGE (img)-[e:AFFECTED_BY_IMAGE]->(g)
ON CREATE SET e.evidence_source = $evidence_source`

// ImpactWorkloadMergeCypher MERGEs (Workload)-[:AFFECTED_BY_WORKLOAD]->
// (AdvisoryGroup) for each exact workload id, both endpoints MATCHed by
// unique id.
const ImpactWorkloadMergeCypher = `UNWIND $rows AS row
MATCH (g:AdvisoryGroup {id: $id})
MATCH (w:Workload {id: row.key})
MERGE (w)-[e:AFFECTED_BY_WORKLOAD]->(g)
ON CREATE SET e.evidence_source = $evidence_source`

// ImpactWorkloadRepoMergeCypher MERGEs the AFFECTED_BY_WORKLOAD edge for a
// repository-scoped workload key (workload:<repository id>, the shape the
// supply-chain impact winners store) to every workload the repository
// DEFINES. The repository is seeked by its unique id, so the expansion is
// bounded by that repository's workload count; an absent repository writes
// nothing.
const ImpactWorkloadRepoMergeCypher = `UNWIND $rows AS row
MATCH (g:AdvisoryGroup {id: $id})
MATCH (r:Repository {id: row.repo_id})-[:DEFINES]->(w:Workload)
MERGE (w)-[e:AFFECTED_BY_WORKLOAD]->(g)
ON CREATE SET e.evidence_source = $evidence_source`

// ImpactImageRetractCypher deletes the group's AFFECTED_BY_IMAGE edges from
// images outside the current digest set. The IN scans the bound $keep list,
// bounded by the group's own degree.
const ImpactImageRetractCypher = `MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_IMAGE]-(img:ContainerImage)
WHERE NOT img.digest IN $keep
DELETE e`

// ImpactImageIndexRetractCypher is ImpactImageRetractCypher for the edges
// from a multi-arch :ContainerImageIndex. Each label keeps its own pattern
// label, never a WHERE label test.
const ImpactImageIndexRetractCypher = `MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_IMAGE]-(img:ContainerImageIndex)
WHERE NOT img.digest IN $keep
DELETE e`

// ImpactWorkloadRetractCypher deletes the group's AFFECTED_BY_WORKLOAD edges
// from workloads that are neither an exact kept id nor DEFINED by a kept
// repository: the same two rules the merges match by, so a replay retracts
// nothing.
const ImpactWorkloadRetractCypher = `MATCH (g:AdvisoryGroup {id: $id})<-[e:AFFECTED_BY_WORKLOAD]-(w:Workload)
WHERE NOT w.id IN $keep
  AND NOT EXISTS { MATCH (r:Repository)-[:DEFINES]->(w) WHERE r.id IN $keep_repo_ids }
DELETE e`

// ReconcileAdvisoryGroupImpactEdges reconciles the group's direct image and
// workload links to group.ImageDigests and group.WorkloadIDs: merges, then a
// keep-list retract per type. A digest anchors on a :ContainerImage or a
// multi-arch :ContainerImageIndex; a workload key is an exact workload id or
// a repository-scoped workload:<repository id> that reaches every workload
// the repository DEFINES. The advisory group handler calls it only after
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
	exactWorkloads, repoIDs := splitWorkloadKeys(workloads)

	// Each retract is its own literal over its named constant, so the
	// queryplan statement-builder manifest pins every text: a loop over a
	// per-type field would leave the manifest an empty, unattributable
	// variant that no drift could fail.
	stmts := w.impactMerges(ImpactImageMergeCypher, "ContainerImage", group.ID, "key", digests)
	stmts = append(stmts, w.impactMerges(ImpactImageIndexMergeCypher, labelContainerImageIndex, group.ID, "key", digests)...)
	stmts = append(stmts, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     ImpactImageRetractCypher,
		Parameters: impactRetractParameters(group.ID, "ContainerImage", digests),
	})
	stmts = append(stmts, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     ImpactImageIndexRetractCypher,
		Parameters: impactRetractParameters(group.ID, labelContainerImageIndex, digests),
	})
	stmts = append(stmts, w.impactMerges(ImpactWorkloadMergeCypher, "Workload", group.ID, "key", exactWorkloads)...)
	stmts = append(stmts, w.impactMerges(ImpactWorkloadRepoMergeCypher, "Workload", group.ID, "repo_id", repoIDs)...)
	workloadRetract := impactRetractParameters(group.ID, "Workload", exactWorkloads)
	workloadRetract["keep_repo_ids"] = repoIDs
	stmts = append(stmts, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     ImpactWorkloadRetractCypher,
		Parameters: workloadRetract,
	})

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

// impactMerges batches one MERGE row per key for the group's impact edges of
// one label, binding each key under field and stamping the group id and
// evidence source on every batch.
func (w *Writer) impactMerges(cypher, label, groupID, field string, keys []string) []sourcecypher.Statement {
	rows := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, map[string]any{field: key})
	}
	stmts := w.batch(cypher, rows, label, "impact_merge")
	for _, stmt := range stmts {
		stmt.Parameters["id"] = groupID
		stmt.Parameters["evidence_source"] = ImpactEvidenceSource
	}
	return stmts
}

// splitWorkloadKeys separates exact workload ids from repository-scoped
// workload keys, returning the exact ids and the repository ids, each sorted
// and deduplicated (the input already is).
func splitWorkloadKeys(keys []string) ([]string, []string) {
	exact := []string{}
	repoIDs := []string{}
	for _, key := range keys {
		if repoID := repoScopedWorkloadRepoID(key); repoID != "" {
			repoIDs = append(repoIDs, repoID)
			continue
		}
		exact = append(exact, key)
	}
	return exact, sortedUnique(repoIDs, func(string) bool { return true })
}

// repoScopedWorkloadRepoID returns the repository id of a repository-scoped
// workload key, workload:repository:<id>, or "" for any other key. A
// workload id names its service after the repository id
// (workload:repository:<id>:<name>, internal/workloadid), so a key with a
// name segment is an exact id.
func repoScopedWorkloadRepoID(key string) string {
	repoID, ok := strings.CutPrefix(key, "workload:")
	if !ok {
		return ""
	}
	rest, ok := strings.CutPrefix(repoID, "repository:")
	if !ok || rest == "" || strings.Contains(rest, ":") {
		return ""
	}
	return repoID
}

// impactRetractParameters binds one keep-list impact retract: the group id,
// the keys that keep their edge, and the phase metadata the executor logs.
func impactRetractParameters(groupID, label string, keep []string) map[string]any {
	return map[string]any{
		"id": groupID, "keep": keep,
		sourcecypher.StatementMetadataPhaseKey:       Phase,
		sourcecypher.StatementMetadataEntityLabelKey: label,
		sourcecypher.StatementMetadataSummaryKey:     fmt.Sprintf("label=%s keep=%d impact_retract", label, len(keep)),
	}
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
