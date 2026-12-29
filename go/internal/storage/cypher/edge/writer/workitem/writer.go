// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	graphmodel "github.com/eshu-hq/eshu/go/internal/contract/model/workitem"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
)

// Phase is the statement-metadata phase every statement of this writer
// carries.
const Phase = "work_item_graph"

// countedKey marks, inside the writer only, a statement that returns a
// counted MatchedCountColumn, and names what that count means. It is removed
// before the statement executes.
const countedKey = "_work_item_counted"

// countKind names what a counted statement's MatchedCountColumn reports.
type countKind string

const (
	// countFenceRejected: node updates and deletes the stored fence outranked.
	countFenceRejected countKind = "fence_rejected"
	// countClaimed: tracking rows whose WorkItem took the claim.
	countClaimed countKind = "claimed"
	// countReleased: tracking rows whose WorkItem still held the claim at
	// release.
	countReleased countKind = "released"
)

// runResult is what one statement run reported.
type runResult struct {
	stats   graphmodel.WriteStats
	counts  map[countKind]int64
	counted bool
}

// Writer persists the work item graph. It implements graphmodel.Writer.
type Writer struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewWorkItemGraphWriter returns a Writer backed by executor. A batchSize of
// 0 or less uses sourcecypher.DefaultBatchSize.
func NewWorkItemGraphWriter(executor sourcecypher.Executor, batchSize int) *Writer {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &Writer{executor: executor, batchSize: batchSize}
}

// WriteWorkItemGraph writes one scope's WorkItem nodes, their owned edges,
// and their tombstones. Statements run one at a time in this order: node
// create, node update, the outbound edge merges, the parent-side CHILD_OF
// reconcile, the outbound and inbound keep-list retracts, then node deletes.
// The retracts complement a keep parameter, so they must not ride a grouped
// transaction retry.
func (w *Writer) WriteWorkItemGraph(ctx context.Context, write graphmodel.Write) (graphmodel.WriteStats, error) {
	if w == nil || w.executor == nil {
		return graphmodel.WriteStats{}, fmt.Errorf("work item graph writer executor is required")
	}
	stmts, err := w.graphStatements(write)
	if err != nil {
		return graphmodel.WriteStats{}, err
	}
	res, err := w.runWorkItemStatements(ctx, stmts)
	if err != nil {
		return graphmodel.WriteStats{}, err
	}
	res.stats.FenceRejected = int(res.counts[countFenceRejected])
	return res.stats, nil
}

// ClaimIncidentTracking stamps claim on each row's WorkItem when the node
// carries the row's exact fence, superseding any earlier claim. Only the
// rows' uid and fence are read. claim must be fresh per attempt.
func (w *Writer) ClaimIncidentTracking(ctx context.Context, rows []graphmodel.TrackingRow, claim string) (graphmodel.ClaimResult, error) {
	if w == nil || w.executor == nil {
		return graphmodel.ClaimResult{}, fmt.Errorf("work item graph writer executor is required")
	}
	params, err := trackingParams(rows, claim)
	if err != nil {
		return graphmodel.ClaimResult{}, err
	}
	res, err := w.runWorkItemStatements(ctx, markWorkItemCounted(w.workItemBatch(TrackingClaimCypher, params, "tracking_claim"), countClaimed))
	if err != nil {
		return graphmodel.ClaimResult{}, err
	}
	return graphmodel.ClaimResult{Claimed: int(res.counts[countClaimed]), Counted: res.counted}, nil
}

// WriteIncidentTracking writes each WorkItem's full TRACKED_BY set under
// claim: it merges the desired edges, retracts the rest, and then releases
// the claim. The merge and retract touch a node only while it carries the
// row's fence and still holds claim, so a write a later claim superseded
// changes no edge.
func (w *Writer) WriteIncidentTracking(ctx context.Context, rows []graphmodel.TrackingRow, claim string) (graphmodel.WriteStats, error) {
	if w == nil || w.executor == nil {
		return graphmodel.WriteStats{}, fmt.Errorf("work item graph writer executor is required")
	}
	params, err := trackingParams(rows, claim)
	if err != nil {
		return graphmodel.WriteStats{}, err
	}
	var stmts []sourcecypher.Statement
	stmts = append(stmts, w.workItemBatch(TrackedByMergeCypher, params, "tracked_by_merge")...)
	stmts = append(stmts, w.workItemBatch(TrackedByRetractCypher, params, "tracked_by_retract")...)
	stmts = append(stmts, markWorkItemCounted(w.workItemBatch(TrackingReleaseCypher, params, "tracking_release"), countReleased)...)
	res, err := w.runWorkItemStatements(ctx, stmts)
	if err != nil {
		return graphmodel.WriteStats{}, err
	}
	res.stats.TrackingReleased = int(res.counts[countReleased])
	return res.stats, nil
}

// ReleaseIncidentTracking removes claim from each row's WorkItem that still
// carries that exact claim token, leaving any newer superseding claim intact.
// Used on error paths after ClaimIncidentTracking succeeded so a failed
// incident read or write does not leave a stale tracking_claim behind.
func (w *Writer) ReleaseIncidentTracking(ctx context.Context, rows []graphmodel.TrackingRow, claim string) error {
	if w == nil || w.executor == nil {
		return fmt.Errorf("work item graph writer executor is required")
	}
	params, err := trackingParams(rows, claim)
	if err != nil {
		return err
	}
	_, err = w.runWorkItemStatements(ctx, markWorkItemCounted(w.workItemBatch(TrackingReleaseCypher, params, "tracking_release"), countReleased))
	return err
}

// trackingParams binds one UNWIND row per tracking row, sorted by uid, each
// carrying the claim token. A blank claim, uid, or fence generation is
// rejected before any statement runs.
func trackingParams(rows []graphmodel.TrackingRow, claim string) ([]map[string]any, error) {
	if strings.TrimSpace(claim) == "" {
		return nil, fmt.Errorf("incident work item tracking needs a claim token")
	}
	sorted := append([]graphmodel.TrackingRow(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].UID < sorted[j].UID })
	params := make([]map[string]any, 0, len(sorted))
	for _, row := range sorted {
		if strings.TrimSpace(row.UID) == "" || strings.TrimSpace(row.Fence.GenerationID) == "" {
			return nil, fmt.Errorf("incident work item tracking row needs a uid and a fence generation")
		}
		uids := append([]string{}, row.IncidentUIDs...)
		sort.Strings(uids)
		params = append(params, map[string]any{
			"uid": row.UID, "generation_id": row.Fence.GenerationID, "fencing_token": row.Fence.Token,
			"observed_at_ns": row.Fence.ObservedAt.UnixNano(), "scope_id": row.ScopeID,
			"evidence_source": graphmodel.EvidenceSourceTracking, "incident_uids": uids, "claim": claim,
		})
	}
	return params, nil
}

func (w *Writer) graphStatements(write graphmodel.Write) ([]sourcecypher.Statement, error) {
	nodes := append([]graphmodel.Node(nil), write.Nodes...)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].UID < nodes[j].UID })
	nodeParams := make([]map[string]any, 0, len(nodes))
	upsertedUIDs := make([]string, 0, len(nodes))
	edgeParams := map[string][]map[string]any{}
	keepParams := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		if strings.TrimSpace(node.UID) == "" || strings.TrimSpace(node.Key) == "" {
			return nil, fmt.Errorf("work item graph node needs a uid and a work_item_key")
		}
		upsertedUIDs = append(upsertedUIDs, node.UID)
		fence := node.Fence.OrGeneration(write.GenerationID)
		base := func() map[string]any {
			return map[string]any{
				"uid": node.UID, "generation_id": fence.GenerationID, "fencing_token": fence.Token,
				"observed_at_ns": fence.ObservedAt.UnixNano(), "scope_id": write.ScopeID,
				"provider": node.Provider, "evidence_source": graphmodel.EvidenceSourceWorkItem,
			}
		}
		props := make(map[string]any, len(node.Properties))
		for k, v := range node.Properties {
			props[k] = v
		}
		row := base()
		row["props"] = props
		hash, err := workItemContentHash(row)
		if err != nil {
			return nil, fmt.Errorf("hash work item graph node %q: %w", node.UID, err)
		}
		row["content_hash"] = hash
		nodeParams = append(nodeParams, row)

		keep := []string{}
		add := func(cypher, key string, edge graphmodel.Edge) {
			r := base()
			r["target_key"] = edge.TargetKey
			edgeParams[cypher] = append(edgeParams[cypher], r)
			keep = append(keep, key)
		}
		for _, repo := range node.RepositoryIDs {
			e := graphmodel.Edge{Type: graphmodel.RelLinkedToRepo, Direction: graphmodel.Outbound, TargetKey: repo}
			add(LinkedToRepoMergeCypher, graphmodel.EdgeKey(e), e)
		}
		if node.ParentKey != "" {
			e := graphmodel.Edge{Type: graphmodel.RelChildOf, Direction: graphmodel.Outbound, TargetKey: node.ParentKey}
			add(ChildOfMergeCypher, graphmodel.EdgeKey(e), e)
		}
		for _, e := range node.Edges {
			cypher, ok := edgeCypher[e.Type+"|"+string(e.Direction)]
			if !ok || strings.TrimSpace(e.TargetKey) == "" {
				return nil, fmt.Errorf("work item graph node %q edge %s/%s is not owned", node.UID, e.Type, e.Direction)
			}
			add(cypher, graphmodel.EdgeKey(e), e)
		}
		sort.Strings(keep)
		k := base()
		k["keep"] = keep
		keepParams = append(keepParams, k)
	}

	var stmts []sourcecypher.Statement
	stmts = append(stmts, w.workItemBatch(NodeCreateCypher, nodeParams, "node_create")...)
	stmts = append(stmts, markWorkItemCounted(w.workItemBatch(NodeUpdateCypher, nodeParams, "node_update"), countFenceRejected)...)
	for _, merge := range edgeMergeOrder {
		stmts = append(stmts, w.workItemBatch(merge.cypher, edgeParams[merge.cypher], "edge_merge "+merge.step)...)
	}
	stmts = append(stmts, w.workItemBatch(ChildrenMergeCypher, keepParams, "edge_merge CHILD_OF children")...)
	stmts = append(stmts, w.workItemBatch(ChildrenRetractCypher, keepParams, "edge_retract CHILD_OF children")...)
	stmts = append(stmts, w.workItemBatch(OutboundRetractCypher, keepParams, "edge_retract outbound")...)
	stmts = append(stmts, w.workItemBatch(InboundRetractCypher, keepParams, "edge_retract inbound")...)
	stmts = append(stmts, documentwriter.WorkItemBridgeStatements(upsertedUIDs, w.batchSize)...)

	dels := append([]graphmodel.Deletion(nil), write.Deletions...)
	sort.Slice(dels, func(i, j int) bool { return dels[i].UID < dels[j].UID })
	delParams := make([]map[string]any, 0, len(dels))
	for _, del := range dels {
		if strings.TrimSpace(del.UID) == "" {
			return nil, fmt.Errorf("work item graph deletion needs a uid")
		}
		fence := del.Fence.OrGeneration(write.GenerationID)
		delParams = append(delParams, map[string]any{
			"uid": del.UID, "generation_id": fence.GenerationID, "fencing_token": fence.Token,
			"observed_at_ns": fence.ObservedAt.UnixNano(),
		})
	}
	stmts = append(stmts, markWorkItemCounted(w.workItemBatch(NodeDeleteCypher, delParams, "node_delete"), countFenceRejected)...)
	return stmts, nil
}

// edgeCypher maps an issue-link edge's type|direction to its merge.
var edgeCypher = map[string]string{
	graphmodel.RelBlocks + "|" + string(graphmodel.Outbound):    BlocksOutMergeCypher,
	graphmodel.RelBlocks + "|" + string(graphmodel.Inbound):     BlocksInMergeCypher,
	graphmodel.RelRelatesTo + "|" + string(graphmodel.Outbound): RelatesToOutMergeCypher,
	graphmodel.RelRelatesTo + "|" + string(graphmodel.Inbound):  RelatesToInMergeCypher,
}

// edgeMergeOrder fixes the merge statement order, so a write's statement
// list is deterministic.
var edgeMergeOrder = []struct{ cypher, step string }{
	{LinkedToRepoMergeCypher, "LINKED_TO_REPO"},
	{ChildOfMergeCypher, "CHILD_OF"},
	{BlocksOutMergeCypher, "BLOCKS out"},
	{BlocksInMergeCypher, "BLOCKS in"},
	{RelatesToOutMergeCypher, "RELATES_TO out"},
	{RelatesToInMergeCypher, "RELATES_TO in"},
}

// runWorkItemStatements executes stmts one at a time. Statements marked
// counted go through sourcecypher.CountedWriteExecutor when the executor
// supports it, and their counts are summed by kind; otherwise they run
// through Execute, the counts stay 0, and counted reports false.
func (w *Writer) runWorkItemStatements(ctx context.Context, stmts []sourcecypher.Statement) (runResult, error) {
	collector := sourcecypher.NewFilteredWriteCountsCollector(
		sourcecypher.WriteCountsCollectorFromContext(ctx),
		func(sourcecypher.WriteCountEntry) bool { return true },
	)
	ctx = sourcecypher.WithWriteCountsCollector(ctx, collector)
	counter, canCount := w.executor.(sourcecypher.CountedWriteExecutor)
	counts := map[countKind]int64{}
	for _, stmt := range stmts {
		kind, isCounted := stmt.Parameters[countedKey].(countKind)
		delete(stmt.Parameters, countedKey)
		if canCount && isCounted {
			n, err := counter.ExecuteCountedWrite(ctx, stmt)
			if err == nil {
				counts[kind] += n
				continue
			}
			if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
				return runResult{}, sourcecypher.WrapRetryableNeo4jError(err)
			}
			canCount = false
		}
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return runResult{}, sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	var stats graphmodel.WriteStats
	for _, entry := range collector.Entries() {
		stats.NodesCreated += int(entry.Counters.NodesCreated)
		stats.NodesDeleted += int(entry.Counters.NodesDeleted)
		stats.EdgesCreated += int(entry.Counters.RelationshipsCreated)
		stats.EdgesDeleted += int(entry.Counters.RelationshipsDeleted)
		stats.PropertiesSet += int(entry.Counters.PropertiesSet)
	}
	return runResult{stats: stats, counts: counts, counted: canCount}, nil
}

// workItemBatch splits rows into UNWIND statements tagged with this writer's
// statement metadata. No rows means no statement.
func (w *Writer) workItemBatch(cypher string, rows []map[string]any, step string) []sourcecypher.Statement {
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
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = graphmodel.LabelWorkItem
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=%s rows=%d %s", graphmodel.LabelWorkItem, len(stmts[i].Parameters["rows"].([]map[string]any)), step,
		)
	}
	return stmts
}

// markWorkItemCounted tags stmts as counted statements of kind.
func markWorkItemCounted(stmts []sourcecypher.Statement, kind countKind) []sourcecypher.Statement {
	for i := range stmts {
		stmts[i].Parameters[countedKey] = kind
	}
	return stmts
}

// workItemContentHash is a sha256 over the row's JSON encoding; encoding/json sorts
// map keys, so equal rows hash equally.
func workItemContentHash(row map[string]any) (string, error) {
	encoded, err := json.Marshal(row)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
