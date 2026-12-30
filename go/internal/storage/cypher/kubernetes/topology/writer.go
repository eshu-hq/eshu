// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// GraphWriter persists and retracts live Kubernetes topology nodes and intra-cluster
// edges through the backend-neutral Executor seam. Upserts are batched UNWIND
// statements dispatched as one group when the executor supports it; every
// retract runs through sequential Execute, never ExecuteGroup, because a
// DELETE inside a managed group transaction can under-apply on the graph backend.
type GraphWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewClusterGraphWriter returns a Writer over executor. A batchSize of 0 or less uses
// sourcecypher.DefaultBatchSize.
func NewClusterGraphWriter(executor sourcecypher.Executor, batchSize int) *GraphWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &GraphWriter{executor: executor, batchSize: batchSize}
}

// WriteKubernetesTopologyNodes upserts rows as label nodes keyed by uid. Every row is filled to
// the label's full declared property set and stamped with scopeID,
// generationID, and evidenceSource. A row with an undeclared key, a blank uid,
// or (for KubernetesSecret) an observation_source outside {inferred_ref,
// live_metadata} fails the whole write before anything reaches the graph.
func (w *GraphWriter) WriteKubernetesTopologyNodes(
	ctx context.Context,
	label string,
	nodes []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	declared, ok := declaredProperties(label)
	if !ok {
		return fmt.Errorf("kubernetes topology node label %q is not in the closed vocabulary", label)
	}
	if len(nodes) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("kubernetes topology writer executor is required")
	}
	allowed := make(map[string]struct{}, len(declared))
	for _, key := range declared {
		allowed[key] = struct{}{}
	}
	rows := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		uid, _ := node["uid"].(string)
		if strings.TrimSpace(uid) == "" {
			return fmt.Errorf("kubernetes topology %s node requires a non-empty uid", label)
		}
		for key := range node {
			if _, ok := allowed[key]; !ok {
				return fmt.Errorf("kubernetes topology %s node carries undeclared property %q", label, key)
			}
		}
		if label == SecretLabel {
			source, _ := node["observation_source"].(string)
			if _, ok := secretObservationSources[source]; !ok {
				return fmt.Errorf("kubernetes topology secret %q observation_source %q is not inferred_ref or live_metadata", uid, source)
			}
		}
		row := make(map[string]any, len(declared))
		for _, key := range declared {
			row[key] = node[key]
		}
		row["id"] = uid
		row["scope_id"] = scopeID
		row["generation_id"] = generationID
		row["evidence_source"] = evidenceSource
		rows = append(rows, row)
	}
	stmts := sourcecypher.BuildBatchedStatements(nodeUpsertCypher(label), rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = label
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf("node=%s rows=%d", label, len(batchRows))
	}
	return w.dispatch(ctx, stmts)
}

// WriteKubernetesTopologyEdges upserts intra-cluster edges. Each row names relationship_type,
// source_label, target_label, source_uid, target_uid, and resolution_method;
// the (type, source, target) triple must be in the closed vocabulary. Rows are
// grouped by triple so each statement interpolates one screened shape.
func (w *GraphWriter) WriteKubernetesTopologyEdges(
	ctx context.Context,
	edges []map[string]any,
	scopeID, generationID, evidenceSource string,
) error {
	if len(edges) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("kubernetes topology writer executor is required")
	}
	grouped := map[[3]string][]map[string]any{}
	for _, edge := range edges {
		relType, _ := edge["relationship_type"].(string)
		source, _ := edge["source_label"].(string)
		target, _ := edge["target_label"].(string)
		if !allowedEdge(relType, source, target) {
			return fmt.Errorf("kubernetes topology edge %s (%s)->(%s) is not in the closed vocabulary", relType, source, target)
		}
		sourceUID, _ := edge["source_uid"].(string)
		targetUID, _ := edge["target_uid"].(string)
		if sourceUID == "" || targetUID == "" {
			return fmt.Errorf("kubernetes topology edge %s requires non-empty source_uid and target_uid", relType)
		}
		row := maps.Clone(edge)
		delete(row, "relationship_type")
		delete(row, "source_label")
		delete(row, "target_label")
		if _, ok := row["resolution_method"]; !ok {
			row["resolution_method"] = nil
		}
		if _, ok := row["cluster_id"]; !ok {
			row["cluster_id"] = nil
		}
		row["scope_id"] = scopeID
		row["generation_id"] = generationID
		row["evidence_source"] = evidenceSource
		key := [3]string{relType, source, target}
		grouped[key] = append(grouped[key], row)
	}
	keys := make([][3]string, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return strings.Join(keys[i][:], "\x00") < strings.Join(keys[j][:], "\x00")
	})
	var stmts []sourcecypher.Statement
	for _, key := range keys {
		cypher := fmt.Sprintf(edgeUpsertCypherFormat, key[1], key[2], key[0])
		batch := sourcecypher.BuildBatchedStatements(cypher, grouped[key], w.batchSize)
		for index := range batch {
			batchRows := batch[index].Parameters["rows"].([]map[string]any)
			batch[index].Operation = sourcecypher.OperationCanonicalUpsert
			batch[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
			batch[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = key[0]
			batch[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
				"edge=%s source=%s target=%s rows=%d", key[0], key[1], key[2], len(batchRows))
		}
		stmts = append(stmts, batch...)
	}
	return w.dispatch(ctx, stmts)
}

// RetractStaleKubernetesTopologyEdges deletes this producer's edges in scopeID that the current
// generation did not refresh, from every source label in clusterID. Use it
// only for a complete snapshot.
func (w *GraphWriter) RetractStaleKubernetesTopologyEdges(ctx context.Context, scopeID, clusterID, generationID, evidenceSource string) error {
	if err := requireArgs("stale-edge retract", scopeID, clusterID, generationID, evidenceSource); err != nil {
		return err
	}
	for _, label := range edgeSourceLabels() {
		if err := w.executeRetract(ctx, staleEdgesCypher(label), label, map[string]any{
			"scope_id": scopeID, "cluster_id": clusterID,
			"generation_id": generationID, "evidence_source": evidenceSource,
		}, fmt.Sprintf("edge=%s retract_stale source=%s", edgeAlternation(), label)); err != nil {
			return err
		}
	}
	return nil
}

// RetractStaleKubernetesTopologyEdgesBySources deletes prior-generation edges only from the
// named source uids, keyed by source label. A partial snapshot uses it so the
// edges of objects it did not observe are left in place.
func (w *GraphWriter) RetractStaleKubernetesTopologyEdgesBySources(
	ctx context.Context,
	scopeID string,
	sources map[string][]string,
	generationID, evidenceSource string,
) error {
	if err := requireArgs("by-source edge retract", scopeID, "-", generationID, evidenceSource); err != nil {
		return err
	}
	labels := make([]string, 0, len(sources))
	for label := range sources {
		if !isEdgeSourceLabel(label) {
			return fmt.Errorf("kubernetes topology edge retract source label %q is not in the closed vocabulary", label)
		}
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		uids := sources[label]
		for start := 0; start < len(uids); start += w.batchSize {
			batch := uids[start:min(start+w.batchSize, len(uids))]
			if err := w.executeRetract(ctx, staleEdgesBySourceCypher(label), label, map[string]any{
				"scope_id": scopeID, "uids": batch,
				"generation_id": generationID, "evidence_source": evidenceSource,
			}, fmt.Sprintf("edge=%s retract_stale source=%s uids=%d", edgeAlternation(), label, len(batch))); err != nil {
				return err
			}
		}
	}
	return nil
}

// RetractStaleKubernetesTopologyNodes detach-deletes this producer's topology nodes in clusterID
// that the current complete snapshot did not refresh, one label at a time.
// Callers run it after the current generation's upserts, and only for a
// complete snapshot, so a failure can never delete current truth.
func (w *GraphWriter) RetractStaleKubernetesTopologyNodes(ctx context.Context, clusterID, generationID, evidenceSource string) error {
	if err := requireArgs("stale-node retract", "-", clusterID, generationID, evidenceSource); err != nil {
		return err
	}
	for _, label := range NodeLabels() {
		if err := w.executeRetract(ctx, staleNodesCypher(label), label, map[string]any{
			"cluster_id": clusterID, "generation_id": generationID, "evidence_source": evidenceSource,
		}, fmt.Sprintf("node=%s retract_absent complete_snapshot=true", label)); err != nil {
			return err
		}
	}
	return nil
}

// RetractAbsentKubernetesTopologyNodesInLabel detach-deletes this producer's
// topology nodes of label in clusterID whose uid is not in keepUIDs. Callers
// run it after the current generation's upserts on a reconcile_complete
// snapshot for labels with zero quarantined facts, covering both
// prior-generation stale nodes and same-generation reopens where previously
// materialized nodes were excluded.
func (w *GraphWriter) RetractAbsentKubernetesTopologyNodesInLabel(
	ctx context.Context,
	clusterID, label string,
	keepUIDs []string,
	evidenceSource string,
) error {
	if err := requireArgs("absent-node retract", "-", clusterID, "-", evidenceSource); err != nil {
		return err
	}
	if _, ok := declaredProperties(label); !ok {
		return fmt.Errorf("kubernetes topology absent-node retract label %q is not in the closed vocabulary", label)
	}
	keep := uniqueSorted(keepUIDs)
	if keep == nil {
		keep = []string{}
	}
	return w.executeRetract(ctx, absentNodesCypher(label), label, map[string]any{
		"cluster_id":      clusterID,
		"keep_uids":       keep,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("node=%s retract_absent_desired keep_uids=%d", label, len(keep)))
}

func isEdgeSourceLabel(label string) bool {
	for _, candidate := range edgeSourceLabels() {
		if candidate == label {
			return true
		}
	}
	return false
}

func requireArgs(op, scopeID, clusterID, generationID, evidenceSource string) error {
	for name, value := range map[string]string{
		"scope_id": scopeID, "cluster_id": clusterID, "generation_id": generationID, "evidence_source": evidenceSource,
	} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("kubernetes topology %s %s is required", op, name)
		}
	}
	return nil
}

func (w *GraphWriter) executeRetract(ctx context.Context, cypher, label string, params map[string]any, summary string) error {
	if w.executor == nil {
		return fmt.Errorf("kubernetes topology writer executor is required")
	}
	params[sourcecypher.StatementMetadataPhaseKey] = Phase
	params[sourcecypher.StatementMetadataEntityLabelKey] = label
	params[sourcecypher.StatementMetadataSummaryKey] = summary
	if err := w.executor.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}

func (w *GraphWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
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
