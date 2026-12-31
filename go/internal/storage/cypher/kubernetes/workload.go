// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// canonicalPhaseKubernetesWorkload names the live KubernetesWorkload node
// materialization phase for grouped-backend statement metadata and diagnostics.
const canonicalPhaseKubernetesWorkload = "kubernetes_workload"

// canonicalKubernetesWorkloadUpsertCypher batches KubernetesWorkload node
// upserts. MERGE is on the stable uid identity only (the collector-emitted
// object_id); mutable properties are SET separately so duplicate input rows and
// reducer retries converge on one node rather than fabricating or duplicating
// graph state. The shape mirrors the proven CloudResource canonical writer so it
// engages the same the graph backend schema-backed uid lookup and Neo4j planner path.
//
// The node's uid is the live object identity (cluster_id, api_group, version,
// resource, namespace, name, k8s metadata.uid). workload_uid carries the raw
// Kubernetes metadata.uid as a property only; it is never the node identity,
// because two distinct live objects can share a name across a delete/recreate
// and the object_id already folds the metadata.uid into the identity tuple.
const canonicalKubernetesWorkloadUpsertCypher = `UNWIND $rows AS row
MERGE (w:KubernetesWorkload {uid: row.uid})
SET w.id = row.uid,
    w.cluster_id = row.cluster_id,
    w.namespace = row.namespace,
    w.name = row.name,
    w.workload_uid = row.workload_uid,
    w.group_version_resource = row.group_version_resource,
    w.service_account = row.service_account,
    w.image_refs = row.image_refs,
    w.selector = row.selector,
    w.correlation_anchors = row.correlation_anchors,
    w.source_fact_id = row.source_fact_id,
    w.stable_fact_key = row.stable_fact_key,
    w.source_system = row.source_system,
    w.source_record_id = row.source_record_id,
    w.source_confidence = row.source_confidence,
    w.collector_kind = row.collector_kind,
    w.scope_id = row.scope_id,
    w.generation_id = row.generation_id,
    w.source_order_key = row.source_order_key,
    w.evidence_source = row.evidence_source`

// retractStaleKubernetesWorkloadNodesCypher removes reducer-owned
// KubernetesWorkload nodes in one cluster scope that were not refreshed by the
// current complete cluster snapshot. Anchored on the kubernetes_workload_cluster_id
// index, scoped to evidence_source and (scope_id IS NULL OR scope_id = $scope_id)
// so legacy pre-stamp nodes and prior generations of this scope retract while
// foreign scopes remain untouched. When $max_source_order_key is non-empty,
// nodes carrying a strictly greater source_order_key are protected so a late
// stale-generation replay can never delete newer generation truth.
const retractStaleKubernetesWorkloadNodesCypher = `MATCH (w:KubernetesWorkload {cluster_id: $cluster_id})
WHERE w.evidence_source = $evidence_source
  AND (w.scope_id IS NULL OR w.scope_id = $scope_id)
  AND coalesce(w.generation_id, "") <> $generation_id
  AND ($max_source_order_key = "" OR coalesce(w.source_order_key, "") <= $max_source_order_key)
DETACH DELETE w`

// WorkloadNodeWriter materializes kubernetes_live.pod_template facts
// into canonical KubernetesWorkload graph nodes. It satisfies the reducer-owned
// KubernetesWorkloadNodeWriter consumer interface and writes through the
// backend-neutral Executor seam.
type WorkloadNodeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewWorkloadNodeWriter returns a WorkloadNodeWriter backed
// by the given Executor. A batchSize of 0 or less uses DefaultBatchSize (500).
func NewWorkloadNodeWriter(executor sourcecypher.Executor, batchSize int) *WorkloadNodeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &WorkloadNodeWriter{executor: executor, batchSize: batchSize}
}

// WriteKubernetesWorkloadNodes upserts KubernetesWorkload nodes for the given
// rows using batched UNWIND statements. When the executor implements
// GroupExecutor all batches are dispatched in a single atomic transaction;
// otherwise they run sequentially. The write is idempotent: the same uid
// converges on one node across batches, retries, and generations.
func (w *WorkloadNodeWriter) WriteKubernetesWorkloadNodes(
	ctx context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("kubernetes workload node writer executor is required")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		cloned := make(map[string]any, len(row)+1)
		for key, value := range row {
			cloned[key] = value
		}
		cloned["evidence_source"] = evidenceSource
		annotated = append(annotated, cloned)
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalKubernetesWorkloadUpsertCypher, annotated, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseKubernetesWorkload
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = "KubernetesWorkload"
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=KubernetesWorkload rows=%d",
			len(batchRows),
		)
	}

	if ge, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
		return nil
	}

	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

// RetractStaleKubernetesWorkloadNodes removes reducer-owned KubernetesWorkload
// nodes absent from one complete cluster snapshot via a single cluster-indexed
// DETACH DELETE statement fenced by scope_id, generation_id, and optional
// maxSourceOrderKey. Dispatches sequentially via Execute, never ExecuteGroup.
func (w *WorkloadNodeWriter) RetractStaleKubernetesWorkloadNodes(
	ctx context.Context,
	clusterID string,
	scopeID string,
	generationID string,
	maxSourceOrderKey string,
	evidenceSource string,
) error {
	clusterID = strings.TrimSpace(clusterID)
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	maxSourceOrderKey = strings.TrimSpace(maxSourceOrderKey)
	evidenceSource = strings.TrimSpace(evidenceSource)
	if clusterID == "" {
		return fmt.Errorf("kubernetes workload stale-node retract cluster_id is required")
	}
	if scopeID == "" {
		return fmt.Errorf("kubernetes workload stale-node retract scope_id is required")
	}
	if generationID == "" {
		return fmt.Errorf("kubernetes workload stale-node retract generation_id is required")
	}
	if evidenceSource == "" {
		return fmt.Errorf("kubernetes workload stale-node retract evidence_source is required")
	}
	if w.executor == nil {
		return fmt.Errorf("kubernetes workload node writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    retractStaleKubernetesWorkloadNodesCypher,
		Parameters: map[string]any{
			"cluster_id":                           clusterID,
			"scope_id":                             scopeID,
			"generation_id":                        generationID,
			"max_source_order_key":                 maxSourceOrderKey,
			"evidence_source":                      evidenceSource,
			sourcecypher.StatementMetadataPhaseKey: canonicalPhaseKubernetesWorkload,
			sourcecypher.StatementMetadataEntityLabelKey: "KubernetesWorkload",
			sourcecypher.StatementMetadataSummaryKey:     "label=KubernetesWorkload retract_absent complete_snapshot=true",
		},
	}
	if err := w.executor.Execute(ctx, stmt); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}
