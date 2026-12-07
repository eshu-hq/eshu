// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logs

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	canonicalPhaseUnifiedLogsToEdge = "canonical_unified_logs_to_edge"
	unifiedLogsToEdgeLabel          = string(edgetype.LogsTo)
)

var unifiedLogsToRelationshipVocabulary = map[string]struct{}{
	string(edgetype.LogsTo): {},
}

var unifiedLogSourceTypeVocabulary = map[string]struct{}{
	"alb_access_logs":    {},
	"nlb_access_logs":    {},
	"waf_logs":           {},
	"vpc_flow_logs":      {},
	"cloudtrail":         {},
	"cloudflare_logpush": {},
}

var unifiedTargetServiceTypeVocabulary = map[string]struct{}{
	"aws_s3_bucket":                 {},
	"aws_cloudwatch_logs_log_group": {},
}

var unifiedResolutionModeVocabulary = map[string]struct{}{
	"arn_exact":      {},
	"name":           {},
	"log_group_name": {},
}

// CanonicalUnifiedLogsToEdgeUpsertCypher merges metadata-only LOGS_TO edges
// between existing CloudResource source and destination log sink nodes without
// fabricating missing nodes.
const CanonicalUnifiedLogsToEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:LOGS_TO]->(target)
SET rel.log_source_type = row.log_source_type,
    rel.log_source_types = row.log_source_types,
    rel.target_service_type = row.target_service_type,
    rel.resolution_mode = row.resolution_mode,
    rel.source_fact_ids = row.source_fact_ids,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractUnifiedLogsToEdgesCypher deletes Phase 2 unified LOGS_TO edges
// owned by this reducer's evidence_source before a fresh generation write.
const RetractUnifiedLogsToEdgesCypher = `MATCH (:CloudResource)-[rel:LOGS_TO]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// UnifiedLogsToWriter materializes metadata-only Phase 2 LOGS_TO edges across
// ELBv2, WAFv2, VPC Flow Logs, CloudTrail, and Cloudflare Logpush.
type UnifiedLogsToWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewUnifiedLogsToWriter builds a batched unified LOGS_TO writer.
func NewUnifiedLogsToWriter(executor sourcecypher.Executor, batchSize int) *UnifiedLogsToWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &UnifiedLogsToWriter{executor: executor, batchSize: batchSize}
}

// WriteUnifiedLogsToEdges validates and writes a bounded batch of unified
// LOGS_TO edge rows tagged with scope_id, generation_id, and evidence_source.
func (w *UnifiedLogsToWriter) WriteUnifiedLogsToEdges(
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
		return fmt.Errorf("unified logs-to edge writer executor is required")
	}
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" || strings.TrimSpace(evidenceSource) == "" {
		return fmt.Errorf("scope_id, generation_id, and evidence_source are required for unified logs-to edges")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if err := validateUnifiedLogsToRow(row); err != nil {
			return err
		}
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	stmts := sourcecypher.BuildBatchedStatements(CanonicalUnifiedLogsToEdgeUpsertCypher, annotated, w.batchSize)
	for i := range stmts {
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseUnifiedLogsToEdge
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = unifiedLogsToEdgeLabel
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s batch=%d/%d generation=%s",
			unifiedLogsToEdgeLabel,
			i+1,
			len(stmts),
			generationID,
		)
	}
	return w.dispatch(ctx, stmts)
}

// RetractUnifiedLogsToEdges removes prior-generation unified LOGS_TO edges
// scoped to scopeIDs and evidenceSource.
func (w *UnifiedLogsToWriter) RetractUnifiedLogsToEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("unified logs-to edge writer executor is required")
	}
	if strings.TrimSpace(evidenceSource) == "" {
		return fmt.Errorf("evidence_source is required for unified logs-to edge retract")
	}

	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractUnifiedLogsToEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseUnifiedLogsToEdge,
			sourcecypher.StatementMetadataEntityLabelKey: unifiedLogsToEdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				unifiedLogsToEdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

func validateUnifiedLogsToRow(row map[string]any) error {
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "relationship_type", unifiedLogsToRelationshipVocabulary, "unified logs-to relationship_type"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "log_source_type", unifiedLogSourceTypeVocabulary, "unified logs-to log_source_type"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "target_service_type", unifiedTargetServiceTypeVocabulary, "unified logs-to target_service_type"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", unifiedResolutionModeVocabulary, "unified logs-to resolution_mode"); err != nil {
		return err
	}
	for _, field := range []string{"source_uid", "target_uid"} {
		raw, ok := row[field].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			return fmt.Errorf("unified logs-to %s must be a non-empty string", field)
		}
	}
	return nil
}

func (w *UnifiedLogsToWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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

// dispatchRetract routes deletes sequentially through Execute so NornicDB v1.1.11
// does not under-apply deletes under ExecuteGroup.
func (w *UnifiedLogsToWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
