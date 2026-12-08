// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toxic

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// ToxicCombinationEvidenceSource stamps Phase 3 :ToxicCombinationFinding
	// nodes and :INVOLVES_RESOURCE edges.
	ToxicCombinationEvidenceSource = "reducer/toxic-combination"

	toxicCombinationPhase     = "toxic_combination"
	toxicCombinationNodeLabel = "ToxicCombinationFinding"
	toxicCombinationEdgeLabel = "INVOLVES_RESOURCE"
)

// ToxicCombinationFindingUpsertCypher upserts Phase 3 :ToxicCombinationFinding
// nodes keyed solely on uid and sets mutable risk-finding attributes cleanly.
const ToxicCombinationFindingUpsertCypher = `UNWIND $rows AS row
MERGE (f:ToxicCombinationFinding {uid: row.uid})
SET f.id = row.uid,
    f.rule_id = row.rule_id,
    f.title = row.finding_title,
    f.severity = row.finding_severity,
    f.risk_score = row.risk_score,
    f.factor_count = row.factor_count,
    f.factors_json = row.factors_json,
    f.factor_ids = row.factor_ids,
    f.evidence_ids = row.evidence_ids,
    f.omitted_collectors = row.omitted_collectors,
    f.host_uid = row.host_uid,
    f.host_arn = row.host_arn,
    f.host_resource_id = row.host_resource_id,
    f.host_name = row.host_name,
    f.account_id = row.account_id,
    f.region = row.region,
    f.environment = row.environment,
    f.scope_id = row.scope_id,
    f.generation_id = row.generation_id,
    f.evidence_source = row.evidence_source`

// ToxicCombinationEdgeUpsertCypher links existing :ToxicCombinationFinding
// nodes to existing :CloudResource nodes via :INVOLVES_RESOURCE without
// fabricating missing CloudResource nodes.
const ToxicCombinationEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (f:ToxicCombinationFinding {uid: row.finding_uid})
MATCH (r:CloudResource {uid: row.resource_uid})
MERGE (f)-[rel:INVOLVES_RESOURCE]->(r)
SET rel.role = row.resource_role,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractToxicCombinationEdgesCypher removes prior-generation
// :INVOLVES_RESOURCE edges (including edges on surviving findings that dropped
// a resource across generations) before node retraction runs.
const RetractToxicCombinationEdgesCypher = `MATCH (f:ToxicCombinationFinding)-[rel:INVOLVES_RESOURCE]->(:CloudResource)
WHERE f.scope_id IN $scope_ids
  AND rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// RetractToxicCombinationFindingsCypher removes prior-generation
// :ToxicCombinationFinding nodes and cascades :INVOLVES_RESOURCE edges for the
// target scopes using the scope_id index.
const RetractToxicCombinationFindingsCypher = `MATCH (f:ToxicCombinationFinding)
WHERE f.scope_id IN $scope_ids
  AND f.evidence_source = $evidence_source
  AND coalesce(f.generation_id, '') <> $generation_id
DETACH DELETE f`

// RetractScopeToxicCombinationFindingsCypher removes all scoped
// :ToxicCombinationFinding nodes regardless of generation_id before rewriting
// on a same-generation refresh.
const RetractScopeToxicCombinationFindingsCypher = `MATCH (f:ToxicCombinationFinding)
WHERE f.scope_id IN $scope_ids
  AND f.evidence_source = $evidence_source
DETACH DELETE f`

const hasScopedToxicCombinationFindingsCypher = `MATCH (f:ToxicCombinationFinding)
WHERE f.scope_id IN $scope_ids
  AND f.evidence_source = $evidence_source
RETURN f.uid AS uid LIMIT 1`

// ToxicCombinationWriter reads host risk signals and persists/retracts
// :ToxicCombinationFinding nodes and :INVOLVES_RESOURCE edges through the
// backend-neutral Executor and PostureExistenceReader seams.
type ToxicCombinationWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
}

// NewToxicCombinationWriter returns a writer backed by executor and reader. A
// batchSize <= 0 uses sourcecypher.DefaultBatchSize.
func NewToxicCombinationWriter(
	executor sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
) *ToxicCombinationWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &ToxicCombinationWriter{
		executor:  executor,
		reader:    reader,
		batchSize: batchSize,
	}
}

// WriteToxicCombinationFindings upserts :ToxicCombinationFinding nodes and
// their :INVOLVES_RESOURCE edges in deterministic UNWIND batches.
func (w *ToxicCombinationWriter) WriteToxicCombinationFindings(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("toxic combination writer executor is required")
	}
	nodeRows := toxicBuildFindingNodeRows(rows, scopeID, generationID, evidenceSource)
	edgeRows := toxicBuildFindingEdgeRows(rows, scopeID, generationID, evidenceSource)

	stmts := toxicBuildWriteStatements(
		ToxicCombinationFindingUpsertCypher,
		nodeRows,
		w.batchSize,
		toxicCombinationNodeLabel,
		"node=ToxicCombinationFinding",
	)
	if len(edgeRows) > 0 {
		edgeStmts := toxicBuildWriteStatements(
			ToxicCombinationEdgeUpsertCypher,
			edgeRows,
			w.batchSize,
			toxicCombinationEdgeLabel,
			"edge=INVOLVES_RESOURCE",
		)
		stmts = append(stmts, edgeStmts...)
	}
	return w.toxicDispatchWrite(ctx, stmts)
}

// RetractToxicCombinationFindings removes prior-generation scoped
// :INVOLVES_RESOURCE edges (so surviving findings do not retain stale resource
// links) and prior-generation :ToxicCombinationFinding nodes sequentially.
func (w *ToxicCombinationWriter) RetractToxicCombinationFindings(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("toxic combination writer executor is required")
	}
	edgeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractToxicCombinationEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       toxicCombinationPhase,
			sourcecypher.StatementMetadataEntityLabelKey: toxicCombinationEdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s delete scopes=%d generation=%s",
				toxicCombinationEdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	nodeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractToxicCombinationFindingsCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       toxicCombinationPhase,
			sourcecypher.StatementMetadataEntityLabelKey: toxicCombinationNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s detach_delete scopes=%d generation=%s",
				toxicCombinationNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.toxicDispatchRetract(ctx, []sourcecypher.Statement{edgeStmt, nodeStmt})
}

// RetractScopeToxicCombinationFindings removes all scoped
// :ToxicCombinationFinding nodes regardless of generation_id before a
// same-generation refresh rewrite.
func (w *ToxicCombinationWriter) RetractScopeToxicCombinationFindings(
	ctx context.Context,
	scopeIDs []string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("toxic combination writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractScopeToxicCombinationFindingsCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       toxicCombinationPhase,
			sourcecypher.StatementMetadataEntityLabelKey: toxicCombinationNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s retract_scope detach_delete scopes=%d",
				toxicCombinationNodeLabel,
				len(scopeIDs),
			),
		},
	}
	return w.toxicDispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

// HasScopedToxicCombinationFindings checks whether any :ToxicCombinationFinding
// owned by scopeIDs and evidenceSource exists so cold scopes skip retract.
func (w *ToxicCombinationWriter) HasScopedToxicCombinationFindings(
	ctx context.Context,
	scopeIDs []string,
	evidenceSource string,
) (bool, error) {
	if len(scopeIDs) == 0 {
		return false, nil
	}
	if w.reader == nil {
		return true, nil
	}
	rows, err := w.reader.Run(ctx, hasScopedToxicCombinationFindingsCypher, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	})
	if err != nil {
		return false, sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("probe toxic combination findings: %w", err))
	}
	return len(rows) > 0, nil
}

func (w *ToxicCombinationWriter) toxicDispatchWrite(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (w *ToxicCombinationWriter) toxicDispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

func toxicBuildWriteStatements(
	cypher string,
	rows []map[string]any,
	batchSize int,
	entityLabel string,
	summaryPrefix string,
) []sourcecypher.Statement {
	stmts := sourcecypher.BuildBatchedStatements(cypher, rows, batchSize)
	for i := range stmts {
		stmts[i].Operation = sourcecypher.OperationCanonicalUpsert
		batchRows := stmts[i].Parameters["rows"].([]map[string]any)
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = toxicCombinationPhase
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = entityLabel
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf("%s rows=%d", summaryPrefix, len(batchRows))
	}
	return stmts
}

func toxicBuildFindingNodeRows(rows []map[string]any, scopeID, generationID, evidenceSource string) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		cloned := sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		})
		delete(cloned, "involved_resources")
		out = append(out, cloned)
	}
	return out
}

type toxicEdgeKey struct {
	findingUID   string
	resourceUID  string
	resourceRole string
}

func toxicBuildFindingEdgeRows(rows []map[string]any, scopeID, generationID, evidenceSource string) []map[string]any {
	seen := make(map[toxicEdgeKey]struct{})
	edges := make([]map[string]any, 0, len(rows))
	addEdge := func(findingUID, resourceUID, role string) {
		findingUID = strings.TrimSpace(findingUID)
		resourceUID = strings.TrimSpace(resourceUID)
		role = strings.TrimSpace(role)
		if findingUID == "" || resourceUID == "" {
			return
		}
		if role == "" {
			role = "involved_resource"
		}
		key := toxicEdgeKey{findingUID: findingUID, resourceUID: resourceUID, resourceRole: role}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		edges = append(edges, map[string]any{
			"finding_uid":     findingUID,
			"resource_uid":    resourceUID,
			"resource_role":   role,
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		})
	}
	for _, row := range rows {
		findingUID := toxicStringVal(row["uid"])
		if findingUID == "" {
			continue
		}
		switch raw := row["involved_resources"].(type) {
		case []map[string]string:
			for _, item := range raw {
				addEdge(findingUID, item["resource_uid"], item["resource_role"])
			}
		case []map[string]any:
			for _, item := range raw {
				addEdge(findingUID, toxicStringVal(item["resource_uid"]), toxicStringVal(item["resource_role"]))
			}
		}
		if hostUID := toxicStringVal(row["host_uid"]); hostUID != "" {
			addEdge(findingUID, hostUID, "target_host")
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		li := toxicStringVal(edges[i]["finding_uid"]) + "\x00" + toxicStringVal(edges[i]["resource_role"]) + "\x00" + toxicStringVal(edges[i]["resource_uid"])
		lj := toxicStringVal(edges[j]["finding_uid"]) + "\x00" + toxicStringVal(edges[j]["resource_role"]) + "\x00" + toxicStringVal(edges[j]["resource_uid"])
		return li < lj
	})
	return edges
}

func toxicStringVal(v any) string {
	s, _ := v.(string)
	return s
}
