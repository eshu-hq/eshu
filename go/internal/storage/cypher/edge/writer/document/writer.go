// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// Phase is the statement-metadata phase every statement of this writer
// carries.
const Phase = "documentation_document_graph"

// fenceCountedKey marks, inside the writer only, a statement that returns
// the fence-rejected count. It is removed before the statement executes.
const fenceCountedKey = "_documentation_document_fence_counted"

// Writer persists the documentation document graph. It implements
// docgraph.Writer.
type Writer struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewDocumentGraphWriter returns a Writer backed by executor. A batchSize of
// 0 or less uses sourcecypher.DefaultBatchSize.
func NewDocumentGraphWriter(executor sourcecypher.Executor, batchSize int) *Writer {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &Writer{executor: executor, batchSize: batchSize}
}

// WriteDocumentGraph writes one scope's DocumentationDocument nodes, their
// AlertRule DOCUMENTED_IN bridge, the generation's deletions, and its sweep.
// Statements run one at a time in this order: node create, node update, the
// bridge retract, the bridge merge, node deletes, then the sweep. The
// retract runs before the merge so a document that became ambiguous loses
// its edges before the merge's single-holder guard is evaluated. The sweep
// complements a keep parameter, so it must not ride a grouped transaction
// retry.
func (w *Writer) WriteDocumentGraph(ctx context.Context, write docgraph.Write) (docgraph.WriteStats, error) {
	if w == nil || w.executor == nil {
		return docgraph.WriteStats{}, fmt.Errorf("documentation document graph writer executor is required")
	}
	stmts, err := w.documentStatements(write)
	if err != nil {
		return docgraph.WriteStats{}, err
	}
	return w.runDocumentStatements(ctx, stmts)
}

func (w *Writer) documentStatements(write docgraph.Write) ([]sourcecypher.Statement, error) {
	documents := append([]docgraph.Document(nil), write.Documents...)
	sort.Slice(documents, func(i, j int) bool { return documents[i].UID < documents[j].UID })
	nodeParams := make([]map[string]any, 0, len(documents))
	bridgeParams := make([]map[string]any, 0, len(documents))
	workItemBridgeParams := make([]map[string]any, 0, len(documents))
	for _, doc := range documents {
		if strings.TrimSpace(doc.UID) == "" || strings.TrimSpace(doc.DocumentID) == "" {
			return nil, fmt.Errorf("documentation document graph node needs a uid and a document_id")
		}
		fence := doc.Fence.OrGeneration(write.GenerationID)
		props := make(map[string]any, len(doc.Properties))
		for k, v := range doc.Properties {
			props[k] = v
		}
		row := documentFenceRow(doc.UID, fence)
		row["scope_id"] = write.ScopeID
		row["evidence_source"] = docgraph.EvidenceSourceDocument
		// A document without a URL stores source_url as null, never "", so
		// the documentation_document_source_url index carries no shared
		// empty key and the bridge's twin lookup never collects every
		// URL-less document (#12263 M5).
		var sourceURL any
		if url := strings.TrimSpace(doc.SourceURL); url != "" {
			sourceURL = url
		}
		props["source_url"] = sourceURL
		if doc.ReferencedWorkItemKeys != nil {
			keys := append([]string(nil), doc.ReferencedWorkItemKeys...)
			sort.Strings(keys)
			props["referenced_work_item_keys"] = keys
		} else if _, has := props["referenced_work_item_keys"]; !has {
			props["referenced_work_item_keys"] = []string{}
		}
		row["source_url"] = sourceURL
		row["props"] = props
		hash, err := documentContentHash(row)
		if err != nil {
			return nil, fmt.Errorf("hash documentation document %q: %w", doc.UID, err)
		}
		row["content_hash"] = hash
		nodeParams = append(nodeParams, row)

		bridge := documentFenceRow(doc.UID, fence)
		bridge["scope_id"] = write.ScopeID
		bridge["evidence_source"] = docgraph.EvidenceSourceAlertRule
		bridgeParams = append(bridgeParams, bridge)

		wiBridge := documentFenceRow(doc.UID, fence)
		wiBridge["scope_id"] = write.ScopeID
		wiBridge["evidence_source"] = docgraph.EvidenceSourceWorkItem
		workItemBridgeParams = append(workItemBridgeParams, wiBridge)
	}

	deletions := append([]docgraph.Deletion(nil), write.Deletions...)
	sort.Slice(deletions, func(i, j int) bool { return deletions[i].UID < deletions[j].UID })
	deleteParams := make([]map[string]any, 0, len(deletions))
	for _, del := range deletions {
		if strings.TrimSpace(del.UID) == "" {
			return nil, fmt.Errorf("documentation document graph deletion needs a uid")
		}
		deleteParams = append(deleteParams, documentFenceRow(del.UID, del.Fence.OrGeneration(write.GenerationID)))
	}

	var sweepParams []map[string]any
	if write.Sweep != nil {
		if strings.TrimSpace(write.ScopeID) == "" {
			return nil, fmt.Errorf("documentation document graph sweep needs a scope id")
		}
		keep := append([]string{}, write.Sweep.Keep...)
		sort.Strings(keep)
		row := documentFenceRow("", write.Sweep.Fence.OrGeneration(write.GenerationID))
		delete(row, "uid")
		row["scope_id"] = write.ScopeID
		row["evidence_source"] = docgraph.EvidenceSourceDocument
		row["keep"] = keep
		sweepParams = []map[string]any{row}
	}

	var stmts []sourcecypher.Statement
	stmts = append(stmts, w.documentBatch(NodeCreateCypher, nodeParams, "node_create")...)
	stmts = append(stmts, markDocumentFenceCounted(w.documentBatch(NodeUpdateCypher, nodeParams, "node_update"))...)
	stmts = append(stmts, w.documentBatch(AlertRuleRetractCypher, bridgeParams, "edge_retract DOCUMENTED_IN alert_rule")...)
	stmts = append(stmts, w.documentBatch(AlertRuleMergeCypher, bridgeParams, "edge_merge DOCUMENTED_IN alert_rule")...)
	stmts = append(stmts, w.documentBatch(WorkItemRetractCypher, workItemBridgeParams, "edge_retract REFERENCES_WORK_ITEM work_item")...)
	stmts = append(stmts, w.documentBatch(WorkItemMergeCypher, workItemBridgeParams, "edge_merge REFERENCES_WORK_ITEM work_item")...)
	stmts = append(stmts, markDocumentFenceCounted(w.documentBatch(NodeDeleteCypher, deleteParams, "node_delete"))...)
	// The sweep is one row; batching it would split nothing.
	stmts = append(stmts, markDocumentFenceCounted(w.documentBatch(NodeSweepCypher, sweepParams, "node_sweep delete"))...)
	return stmts, nil
}

func documentFenceRow(uid string, fence docgraph.Fence) map[string]any {
	return map[string]any{
		"uid": uid, "generation_id": fence.GenerationID, "fencing_token": fence.Token,
		"observed_at_ns": fence.ObservedAt.UnixNano(),
	}
}

// runDocumentStatements executes stmts one at a time. Statements marked fence-counted go
// through sourcecypher.CountedWriteExecutor when the executor supports it,
// and their sum is WriteStats.FenceRejected; otherwise they run through
// Execute and the count stays 0.
func (w *Writer) runDocumentStatements(ctx context.Context, stmts []sourcecypher.Statement) (docgraph.WriteStats, error) {
	collector := sourcecypher.NewFilteredWriteCountsCollector(
		sourcecypher.WriteCountsCollectorFromContext(ctx),
		func(sourcecypher.WriteCountEntry) bool { return true },
	)
	ctx = sourcecypher.WithWriteCountsCollector(ctx, collector)
	counter, canCount := w.executor.(sourcecypher.CountedWriteExecutor)
	var rejected int64
	for _, stmt := range stmts {
		if canCount && stmt.Parameters[fenceCountedKey] == true {
			delete(stmt.Parameters, fenceCountedKey)
			n, err := counter.ExecuteCountedWrite(ctx, stmt)
			if err == nil {
				rejected += n
				continue
			}
			if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
				return docgraph.WriteStats{}, sourcecypher.WrapRetryableNeo4jError(err)
			}
			canCount = false
		}
		delete(stmt.Parameters, fenceCountedKey)
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return docgraph.WriteStats{}, sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	stats := docgraph.WriteStats{FenceRejected: int(rejected)}
	for _, entry := range collector.Entries() {
		stats.NodesCreated += int(entry.Counters.NodesCreated)
		stats.NodesDeleted += int(entry.Counters.NodesDeleted)
		stats.EdgesCreated += int(entry.Counters.RelationshipsCreated)
		stats.EdgesDeleted += int(entry.Counters.RelationshipsDeleted)
		stats.PropertiesSet += int(entry.Counters.PropertiesSet)
	}
	return stats, nil
}

// documentBatch splits rows into UNWIND statements tagged with this writer's
// statement metadata. No rows means no statement.
func (w *Writer) documentBatch(cypher string, rows []map[string]any, step string) []sourcecypher.Statement {
	if len(rows) == 0 {
		return nil
	}
	operation := sourcecypher.OperationCanonicalUpsert
	if strings.Contains(step, "retract") || strings.Contains(step, "delete") {
		operation = sourcecypher.OperationCanonicalRetract
	}
	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, w.batchSize)
	for i := range stmts {
		stmts[i].Operation = operation
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = docgraph.LabelDocument
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d %s", docgraph.LabelDocument, len(stmts[i].Parameters["rows"].([]map[string]any)), step,
		)
	}
	return stmts
}

func markDocumentFenceCounted(stmts []sourcecypher.Statement) []sourcecypher.Statement {
	for i := range stmts {
		stmts[i].Parameters[fenceCountedKey] = true
	}
	return stmts
}

// documentContentHash is a sha256 over the row's JSON encoding; encoding/json sorts
// map keys, so equal rows hash equally.
func documentContentHash(row map[string]any) (string, error) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
