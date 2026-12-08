// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package broad

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// IAMBroadGrantEvidenceSource stamps IAMWildcardScope nodes and CAN_PERFORM_BROAD edges.
	IAMBroadGrantEvidenceSource = "reducer/iam-broad-grant"

	canonicalPhaseIAMBroadGrantEdge = "iam_broad_grant"
	iamWildcardScopeNodeLabel       = "IAMWildcardScope"
)

// WildcardScopeUpsertCypher upserts IAMWildcardScope nodes and CAN_PERFORM_BROAD edges for existing principals.
const WildcardScopeUpsertCypher = `UNWIND $rows AS row
MATCH (p:CloudResource {uid: row.principal_uid})
MERGE (scope:IAMWildcardScope {uid: row.uid})
SET scope.id = row.id,
    scope.account_id = row.account_id,
    scope.scope_kind = row.scope_kind,
    scope.service = row.service,
    scope.resource_pattern = row.resource_pattern,
    scope.scope_id = row.scope_id,
    scope.generation_id = row.generation_id,
    scope.evidence_source = row.evidence_source
MERGE (p)-[rel:CAN_PERFORM_BROAD]->(scope)
SET rel.actions = row.actions,
    rel.action_count = row.action_count,
    rel.wildcard_tier = row.wildcard_tier,
    rel.conditioned = row.conditioned,
    rel.condition_keys = row.condition_keys,
    rel.grant_sources = row.grant_sources,
    rel.evaluation_scope = row.evaluation_scope,
    rel.confidence_tier = row.confidence_tier,
    rel.resolution_mode = row.resolution_mode,
    rel.source_fact_ids = row.source_fact_ids,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractIAMBroadGrantEdgesCypher removes prior-generation scoped CAN_PERFORM_BROAD edges
// even when another principal in the current generation keeps the shared :IAMWildcardScope node alive.
const RetractIAMBroadGrantEdgesCypher = `MATCH (:CloudResource)-[rel:CAN_PERFORM_BROAD]->(:IAMWildcardScope)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// RetractIAMBroadGrantsCypher removes prior-generation scoped IAMWildcardScope nodes and cascades CAN_PERFORM_BROAD edges.
const RetractIAMBroadGrantsCypher = `MATCH (n:IAMWildcardScope)
WHERE n.scope_id IN $scope_ids
  AND n.evidence_source = $evidence_source
  AND coalesce(n.generation_id, '') <> $generation_id
DETACH DELETE n`

// RetractScopeIAMBroadGrantEdgesCypher removes all scoped CAN_PERFORM_BROAD edges regardless of generation_id
// before rewriting a same-generation recommit or completion wake.
const RetractScopeIAMBroadGrantEdgesCypher = `MATCH (:CloudResource)-[rel:CAN_PERFORM_BROAD]->(:IAMWildcardScope)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// RetractScopeIAMBroadGrantsCypher removes all scoped IAMWildcardScope nodes regardless of generation_id
// before rewriting a same-generation recommit or completion wake.
const RetractScopeIAMBroadGrantsCypher = `MATCH (n:IAMWildcardScope)
WHERE n.scope_id IN $scope_ids
  AND n.evidence_source = $evidence_source
DETACH DELETE n`

// WildcardScopeWriter persists and retracts IAMWildcardScope nodes and CAN_PERFORM_BROAD edges.
type WildcardScopeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewWildcardScopeWriter constructs an IAM broad-grant graph writer.
func NewWildcardScopeWriter(executor sourcecypher.Executor, batchSize int) *WildcardScopeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &WildcardScopeWriter{executor: executor, batchSize: batchSize}
}

// WriteIAMBroadGrants upserts IAMWildcardScope nodes and CAN_PERFORM_BROAD edges in batches.
func (w *WildcardScopeWriter) WriteIAMBroadGrants(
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
		return fmt.Errorf("iam broad grant writer executor is required")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	stmts := sourcecypher.BuildBatchedStatements(WildcardScopeUpsertCypher, annotated, w.batchSize)
	for index := range stmts {
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseIAMBroadGrantEdge
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = iamWildcardScopeNodeLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=CAN_PERFORM_BROAD rows=%d",
			len(batchRows),
		)
	}
	return w.dispatch(ctx, stmts)
}

// RetractIAMBroadGrants removes prior-generation CAN_PERFORM_BROAD edges and
// IAMWildcardScope nodes sequentially via Execute so revoked edges on shared
// IAMWildcardScope nodes are deleted even when another principal retains the node.
func (w *WildcardScopeWriter) RetractIAMBroadGrants(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("iam broad grant writer executor is required")
	}
	edgeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractIAMBroadGrantEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIAMBroadGrantEdge,
			sourcecypher.StatementMetadataEntityLabelKey: "CAN_PERFORM_BROAD",
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=CAN_PERFORM_BROAD retract scopes=%d generation=%s",
				len(scopeIDs),
				generationID,
			),
		},
	}
	nodeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractIAMBroadGrantsCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIAMBroadGrantEdge,
			sourcecypher.StatementMetadataEntityLabelKey: iamWildcardScopeNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s detach_delete scopes=%d generation=%s",
				iamWildcardScopeNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{edgeStmt, nodeStmt})
}

// RetractScopeIAMBroadGrants removes all scoped CAN_PERFORM_BROAD edges and
// IAMWildcardScope nodes sequentially regardless of generation_id before a
// same-generation refresh rewrite.
func (w *WildcardScopeWriter) RetractScopeIAMBroadGrants(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("iam broad grant writer executor is required")
	}
	edgeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractScopeIAMBroadGrantEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIAMBroadGrantEdge,
			sourcecypher.StatementMetadataEntityLabelKey: "CAN_PERFORM_BROAD",
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=CAN_PERFORM_BROAD retract_scope scopes=%d generation=%s",
				len(scopeIDs),
				generationID,
			),
		},
	}
	nodeStmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractScopeIAMBroadGrantsCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIAMBroadGrantEdge,
			sourcecypher.StatementMetadataEntityLabelKey: iamWildcardScopeNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s retract_scope detach_delete scopes=%d generation=%s",
				iamWildcardScopeNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{edgeStmt, nodeStmt})
}

func (w *WildcardScopeWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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

// dispatchRetract runs DETACH DELETE statements sequentially through Execute,
// never ExecuteGroup, so NornicDB v1.1.11 never under-applies deletes.
func (w *WildcardScopeWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
