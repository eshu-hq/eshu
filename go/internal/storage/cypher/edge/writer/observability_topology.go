// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
)

// WriteObservabilityTopology materializes one generation of observability
// topology nodes and exact cross-domain bridges (#12236) through the same
// executor as the COVERS writer. It is a method on the existing writer so
// production wiring that already constructs ObservabilityCoverageEdgeWriter
// gains topology writes with no new constructor. complete must be true only
// for a complete (non-delta) generation; it gates the stale sweeps.
func (w *ObservabilityCoverageEdgeWriter) WriteObservabilityTopology(
	ctx context.Context,
	nodes, edges []map[string]any,
	scopeID, generationID, evidenceSource string,
	complete bool,
) error {
	if w.executor == nil {
		return fmt.Errorf("observability topology writer executor is required")
	}
	return writeTopology(ctx, w.executor, w.batchSize, canonicalPhaseObsTopology, observabilityTopologyEdgeName, nodes, edges, scopeID, generationID, evidenceSource, complete)
}

// WritePagerDutyTopology is the PagerDuty-side twin of
// WriteObservabilityTopology on the incident-routing writer (#12236).
func (w *IncidentRoutingEvidenceWriter) WritePagerDutyTopology(
	ctx context.Context,
	nodes, edges []map[string]any,
	scopeID, generationID, evidenceSource string,
	complete bool,
) error {
	if w.executor == nil {
		return fmt.Errorf("pagerduty topology writer executor is required")
	}
	return writeTopology(ctx, w.executor, w.batchSize, canonicalPhasePagerDutyTopo, pagerDutyTopologyEdgeName, nodes, edges, scopeID, generationID, evidenceSource, complete)
}

// writeTopology runs one topology batch in a fixed order: node upserts,
// then the AlertRule side of the documentation DOCUMENTED_IN bridge
// (retract, then merge; #12263 ruling F2a), then — only for a complete
// generation — the per-source desired-set edge
// retract, then edge upserts, then — also complete-only — the stale edge
// and node sweeps. A delta generation deletes nothing. A retry of the same
// batch converges on the same graph: every write is a MERGE on a stable
// identity and every retract is scoped to this evidence_source. The
// documentation bridge runs for delta and complete generations alike: it
// compares the upserted runbook_url with the document's source_url rather
// than inferring absence from the generation, so a delta that re-points a
// rule converges too.
func writeTopology(
	ctx context.Context,
	executor sourcecypher.Executor,
	batchSize int,
	phase, entityLabel string,
	nodes, edges []map[string]any,
	scopeID, generationID, evidenceSource string,
	complete bool,
) error {
	nodeStmts, alertRuleUIDs, err := topologyNodeStatements(nodes, batchSize, phase, entityLabel, scopeID, generationID, evidenceSource)
	if err != nil {
		return err
	}
	edgeStmts, desired, err := topologyEdgeStatements(edges, batchSize, phase, entityLabel, scopeID, generationID, evidenceSource)
	if err != nil {
		return err
	}
	if err := dispatchTopology(ctx, executor, nodeStmts); err != nil {
		return err
	}
	if err := dispatchTopology(ctx, executor, documentwriter.AlertRuleBridgeStatements(alertRuleUIDs, batchSize)); err != nil {
		return err
	}
	// Every retract is complete-only: a delta generation does not
	// enumerate a source's full fact set, so an edge absent from the delta
	// (e.g. from a fact kind the delta does not carry) is not evidence the
	// edge is gone. The desired-set retract therefore waits for the next
	// complete generation alongside the generation sweeps.
	if complete {
		if err := dispatchTopology(ctx, executor, topologyDesiredSetStatements(desired, batchSize, phase, entityLabel, scopeID, evidenceSource)); err != nil {
			return err
		}
	}
	if err := dispatchTopology(ctx, executor, edgeStmts); err != nil {
		return err
	}
	if !complete {
		return nil
	}
	return dispatchTopology(ctx, executor, topologySweepStatements(phase, entityLabel, scopeID, generationID, evidenceSource))
}

// topologyNodeStatements screens node rows against the closed label/property
// vocabulary and builds one batched upsert per label. It also returns the
// upserted AlertRule uids, which drive the documentation bridge.
func topologyNodeStatements(
	nodes []map[string]any, batchSize int, phase, entityLabel, scopeID, generationID, evidenceSource string,
) ([]sourcecypher.Statement, []string, error) {
	grouped := map[string][]map[string]any{}
	var alertRuleUIDs []string
	for _, node := range nodes {
		label, row, err := screenTopologyNode(node, scopeID, generationID, evidenceSource)
		if err != nil {
			return nil, nil, err
		}
		grouped[label] = append(grouped[label], row)
		if label == AlertRuleLabel {
			alertRuleUIDs = append(alertRuleUIDs, stringField(row, "uid"))
		}
	}
	labels := make([]string, 0, len(grouped))
	for label := range grouped {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	var stmts []sourcecypher.Statement
	for _, label := range labels {
		cypher := topologyNodeUpsertCypher(label)
		stmts = append(stmts, stampTopologyBatches(cypher, grouped[label], batchSize, phase, entityLabel, label)...)
	}
	return stmts, alertRuleUIDs, nil
}

// screenTopologyNode validates one node row and returns its label plus a
// completed row carrying every declared property (nil when absent).
func screenTopologyNode(node map[string]any, scopeID, generationID, evidenceSource string) (string, map[string]any, error) {
	label, _ := node["label"].(string)
	props, ok := topologyDeclaredProperties(label)
	if !ok {
		return "", nil, fmt.Errorf("observability topology node label %q is outside the closed vocabulary", label)
	}
	uid, _ := node["uid"].(string)
	if strings.TrimSpace(uid) == "" || uid != strings.TrimSpace(uid) {
		return "", nil, fmt.Errorf("observability topology %s node uid must be a non-blank string", label)
	}
	allowed := make(map[string]struct{}, len(props)+1)
	allowed["label"] = struct{}{}
	for _, prop := range props {
		allowed[prop] = struct{}{}
	}
	for key := range node {
		if _, ok := allowed[key]; !ok {
			return "", nil, fmt.Errorf("observability topology %s node carries undeclared property %q", label, key)
		}
	}
	row := make(map[string]any, len(props))
	for _, prop := range props {
		if value, present := node[prop]; present {
			row[prop] = value
		} else {
			row[prop] = nil
		}
	}
	row["id"] = uid
	row["scope_id"] = scopeID
	row["generation_id"] = generationID
	row["evidence_source"] = evidenceSource
	return label, row, nil
}

// topologyDesiredSource collects one uid-source's keep keys for the
// desired-set retract.
type topologyDesiredSource struct {
	label    string
	keepKeys map[string]struct{}
}

// topologyEdgeStatements screens edge rows, groups them by shape, and builds
// the upsert statements plus the per-source desired sets.
func topologyEdgeStatements(
	edges []map[string]any, batchSize int, phase, entityLabel, scopeID, generationID, evidenceSource string,
) ([]sourcecypher.Statement, map[string]*topologyDesiredSource, error) {
	type shapeKey struct {
		relType string
		shape   topologyEdgeShape
	}
	grouped := map[shapeKey][]map[string]any{}
	desired := map[string]*topologyDesiredSource{}
	for _, edge := range edges {
		relType, shape, row, err := screenTopologyEdge(edge, scopeID, generationID, evidenceSource)
		if err != nil {
			return nil, nil, err
		}
		key := shapeKey{relType, shape}
		grouped[key] = append(grouped[key], row)
		if shape.sourceKind == topologyMatchUID {
			sourceUID, _ := row["source_uid"].(string)
			entry, present := desired[sourceUID]
			if !present {
				entry = &topologyDesiredSource{label: shape.source, keepKeys: map[string]struct{}{}}
				desired[sourceUID] = entry
			}
			entry.keepKeys[row["keep_key"].(string)] = struct{}{}
		}
	}
	keys := make([]shapeKey, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].relType != keys[j].relType {
			return keys[i].relType < keys[j].relType
		}
		if keys[i].shape.source != keys[j].shape.source {
			return keys[i].shape.source < keys[j].shape.source
		}
		return keys[i].shape.target < keys[j].shape.target
	})
	var stmts []sourcecypher.Statement
	for _, key := range keys {
		cypher := topologyEdgeUpsertCypher(key.relType, key.shape)
		summaryLabel := key.shape.source + "->" + key.shape.target + ":" + key.relType
		stmts = append(stmts, stampTopologyBatches(cypher, grouped[key], batchSize, phase, entityLabel, summaryLabel)...)
	}
	return stmts, desired, nil
}

// screenTopologyEdge validates one edge row against the closed vocabulary
// and returns its type, shape, and a completed row.
func screenTopologyEdge(edge map[string]any, scopeID, generationID, evidenceSource string) (string, topologyEdgeShape, map[string]any, error) {
	relType, _ := edge["relationship_type"].(string)
	if !edgetype.IsRegistered(relType) {
		return "", topologyEdgeShape{}, nil, fmt.Errorf("observability topology relationship_type %q is not a registered edge type", relType)
	}
	sourceLabel, _ := edge["source_label"].(string)
	targetLabel, _ := edge["target_label"].(string)
	sourceKind, _ := edge["source_match_kind"].(string)
	shape, ok := topologyAllowedShape(relType, sourceLabel, targetLabel, sourceKind)
	if !ok {
		return "", topologyEdgeShape{}, nil, fmt.Errorf("observability topology edge %s %s->%s is outside the closed vocabulary", relType, sourceLabel, targetLabel)
	}
	row := maps.Clone(edge)
	delete(row, "relationship_type")
	delete(row, "source_label")
	delete(row, "target_label")
	delete(row, "source_match_kind")
	for _, key := range []string{"source_uid", "source_key", "target_key", "cluster", "namespace", "repo_id"} {
		if _, present := row[key]; !present {
			row[key] = ""
		}
	}
	if err := validateTopologyEdgeKeys(relType, shape, row); err != nil {
		return "", topologyEdgeShape{}, nil, err
	}
	row["keep_key"] = topologyKeepKey(relType, shape, row)
	row["scope_id"] = scopeID
	row["generation_id"] = generationID
	row["evidence_source"] = evidenceSource
	return relType, shape, row, nil
}

// validateTopologyEdgeKeys rejects partial exact keys: every field a match
// kind reads must be a non-blank string, so a bridge can never degrade into
// a name-only or namespace-only match.
func validateTopologyEdgeKeys(relType string, shape topologyEdgeShape, row map[string]any) error {
	required := map[string]bool{"target_key": true, "resolution_method": true}
	switch shape.sourceKind {
	case topologyMatchUID:
		required["source_uid"] = true
	case topologyMatchName:
		required["source_key"] = true
	case topologyMatchRepositoryID, topologyMatchProviderID, topologyMatchK8sWorkload,
		topologyMatchK8sNamespace, topologyMatchWorkloadNameRepo, topologyMatchRemoteURL:
		return fmt.Errorf("observability topology edge %s uses unsupported source match kind %q", relType, shape.sourceKind)
	}
	switch shape.targetKind {
	case topologyMatchK8sWorkload:
		required["cluster"] = true
		required["namespace"] = true
	case topologyMatchK8sNamespace:
		required["cluster"] = true
	case topologyMatchWorkloadNameRepo:
		required["repo_id"] = true
	case topologyMatchUID, topologyMatchRepositoryID, topologyMatchProviderID,
		topologyMatchName, topologyMatchRemoteURL:
		// target_key is already required for these kinds.
	}
	for key := range required {
		value, _ := row[key].(string)
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("observability topology edge %s requires non-blank %s for its exact match", relType, key)
		}
	}
	return nil
}

// topologyKeepKey is the desired-set identity stored on the relationship: it
// names the type, both endpoint labels and match kinds, and every exact-key
// field, so two bridges of one type to different exact targets never share
// a keep entry.
func topologyKeepKey(relType string, shape topologyEdgeShape, row map[string]any) string {
	return strings.Join([]string{
		relType, shape.source, string(shape.sourceKind), shape.target, string(shape.targetKind),
		stringField(row, "source_key"), stringField(row, "target_key"),
		stringField(row, "cluster"), stringField(row, "namespace"), stringField(row, "repo_id"),
	}, "|")
}

// topologyDesiredSetStatements builds one desired-set retract batch per
// source label.
func topologyDesiredSetStatements(
	desired map[string]*topologyDesiredSource, batchSize int, phase, entityLabel, scopeID, evidenceSource string,
) []sourcecypher.Statement {
	byLabel := map[string][]map[string]any{}
	for sourceUID, entry := range desired {
		keep := make([]string, 0, len(entry.keepKeys))
		for key := range entry.keepKeys {
			keep = append(keep, key)
		}
		sort.Strings(keep)
		keepAny := make([]any, len(keep))
		for i, key := range keep {
			keepAny[i] = key
		}
		byLabel[entry.label] = append(byLabel[entry.label], map[string]any{
			"source_uid": sourceUID,
			"keep_keys":  keepAny,
		})
	}
	labels := make([]string, 0, len(byLabel))
	for label := range byLabel {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	var stmts []sourcecypher.Statement
	for _, label := range labels {
		rows := byLabel[label]
		sort.Slice(rows, func(i, j int) bool { return stringField(rows[i], "source_uid") < stringField(rows[j], "source_uid") })
		batches := stampTopologyBatches(topologyDesiredSetRetractCypher(label), rows, batchSize, phase, entityLabel, label+" desired-set retract")
		for i := range batches {
			batches[i].Operation = sourcecypher.OperationCanonicalRetract
			batches[i].Parameters["scope_id"] = scopeID
			batches[i].Parameters["evidence_source"] = evidenceSource
		}
		stmts = append(stmts, batches...)
	}
	return stmts
}

// topologySweepStatements builds the complete-generation stale sweeps.
func topologySweepStatements(phase, entityLabel, scopeID, generationID, evidenceSource string) []sourcecypher.Statement {
	var stmts []sourcecypher.Statement
	sweep := func(cypherText, summary string) {
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    cypherText,
			Parameters: map[string]any{
				"scope_id":                                   scopeID,
				"generation_id":                              generationID,
				"evidence_source":                            evidenceSource,
				sourcecypher.StatementMetadataPhaseKey:       phase,
				sourcecypher.StatementMetadataEntityLabelKey: entityLabel,
				sourcecypher.StatementMetadataSummaryKey:     summary,
			},
		})
	}
	for _, label := range topologySourceLabels() {
		sweep(topologyStaleEdgeSweepCypher(label), label+" stale edge sweep")
	}
	for _, label := range topologyNodeLabelsSorted() {
		sweep(topologyStaleNodeSweepCypher(label), label+" stale node sweep")
	}
	return stmts
}

// stampTopologyBatches batches rows and stamps statement metadata.
func stampTopologyBatches(cypher string, rows []map[string]any, batchSize int, phase, entityLabel, summaryLabel string) []sourcecypher.Statement {
	batches := sourcecypher.BuildBatchedStatements(cypher, rows, batchSize)
	for i := range batches {
		batchRows := batches[i].Parameters["rows"].([]map[string]any)
		batches[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = phase
		batches[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = entityLabel
		batches[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf("topology=%s rows=%d", summaryLabel, len(batchRows))
	}
	return batches
}

// dispatchTopology runs statements sequentially, wrapping backend errors as
// retryable like the sibling writers. Sequential (not grouped) because edge
// upserts must see this batch's committed node upserts.
func dispatchTopology(ctx context.Context, executor sourcecypher.Executor, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

// stringField reads a string row field, blank when absent or mistyped.
func stringField(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}
