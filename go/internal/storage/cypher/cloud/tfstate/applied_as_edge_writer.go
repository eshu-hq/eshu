// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// Phase identifies the Terraform-state-to-cloud-resource APPLIED_AS phase for
	// grouped-backend statement metadata and diagnostics.
	Phase = "terraform_state_cloud_edge"

	// EdgeLabel is the bounded entity-label tag for statement metadata.
	EdgeLabel = "APPLIED_AS"

	// EvidenceSource identifies APPLIED_AS edges materialized by the
	// reducer/cloud/tfstate domain so scope-scoped retracts never disturb other
	// writers.
	EvidenceSource = "reducer/tfstate-cloud"

	// ResolutionModeARNExact records that an APPLIED_AS edge was promoted from
	// a unique exact ARN join between an active terraform_state_resource and a
	// CloudResource node.
	ResolutionModeARNExact = "arn_exact"

	// UpsertAppliedAsEdgesCypher is the production upsert template registered
	// alongside the tfstate_cloud materialized-edge family.
	UpsertAppliedAsEdgesCypher = appliedAsEdgeUpsertCypher

	// RetractAppliedAsEdgesCypher is the production retract template registered
	// alongside the tfstate_cloud materialized-edge family.
	RetractAppliedAsEdgesCypher = retractAppliedAsEdgesCypher
)

var (
	appliedAsRelationshipVocabulary = map[string]struct{}{
		"APPLIED_AS": {},
	}
	appliedAsResolutionModeVocabulary = map[string]struct{}{
		ResolutionModeARNExact: {},
	}
)

const appliedAsEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (source:TerraformStateResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:APPLIED_AS]->(target)
SET rel.relationship_type = row.relationship_type,
    rel.resolution_mode = row.resolution_mode,
    rel.resource_type = row.resource_type,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

const retractAppliedAsEdgesCypher = `MATCH (:TerraformStateResource)-[rel:APPLIED_AS]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// AppliedAsEdgeWriter materializes and retracts canonical
// (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource) edges through the
// backend-neutral Executor seam.
type AppliedAsEdgeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewAppliedAsEdgeWriter returns an AppliedAsEdgeWriter backed by executor. A
// non-positive batchSize defaults to sourcecypher.DefaultBatchSize.
func NewAppliedAsEdgeWriter(executor sourcecypher.Executor, batchSize int) *AppliedAsEdgeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &AppliedAsEdgeWriter{executor: executor, batchSize: batchSize}
}

// WriteAppliedAsEdges upserts (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
// edges using batched MATCH-MATCH-MERGE statements without fabricating missing
// endpoint nodes.
func (w *AppliedAsEdgeWriter) WriteAppliedAsEdges(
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
		return fmt.Errorf("tfstate applied_as edge writer executor is required")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if _, err := sourcecypher.ValidateStaticGraphToken(
			row, "relationship_type", appliedAsRelationshipVocabulary, "tfstate applied_as relationship_type",
		); err != nil {
			return err
		}
		if _, err := sourcecypher.ValidateStaticGraphToken(
			row, "resolution_mode", appliedAsResolutionModeVocabulary, "tfstate applied_as resolution_mode",
		); err != nil {
			return err
		}
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	stmts := sourcecypher.BuildBatchedStatements(appliedAsEdgeUpsertCypher, annotated, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = EdgeLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s rows=%d",
			EdgeLabel,
			len(batchRows),
		)
	}
	return w.dispatch(ctx, stmts)
}

// RetractAppliedAsEdges deletes prior APPLIED_AS edges owned by scopeIDs and
// evidenceSource via sequential Execute calls (never ExecuteGroup).
func (w *AppliedAsEdgeWriter) RetractAppliedAsEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("tfstate applied_as edge writer executor is required")
	}

	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    retractAppliedAsEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       Phase,
			sourcecypher.StatementMetadataEntityLabelKey: EdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				EdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

func (w *AppliedAsEdgeWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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

func (w *AppliedAsEdgeWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
