// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package image

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// canonicalPhaseCloudResourceContainerImageEdge names the AWS cloud-image edge
// projection phase for grouped-backend statement metadata and diagnostics
// (issue #5450).
const canonicalPhaseCloudResourceContainerImageEdge = "cloud_resource_container_image_edge"

// CanonicalCloudResourceContainerImageEdgeUpsertCypherFormat and
// RetractCloudResourceContainerImageEdgesCypher are the exported aliases
// the materialized-edge family registry holds (IdentityCypher,
// RetractCypher) beside its cloud_resource_container_image row, so the
// drift guards pin the production templates rather than a copied literal.
const (
	// CanonicalCloudResourceContainerImageEdgeUpsertCypherFormat is the
	// production upsert template this family's registry row holds.
	CanonicalCloudResourceContainerImageEdgeUpsertCypherFormat = canonicalCloudResourceContainerImageEdgeUpsertCypherFormat
	// RetractCloudResourceContainerImageEdgesCypher is the production
	// retract template this family's registry row holds.
	RetractCloudResourceContainerImageEdgesCypher = retractCloudResourceContainerImageEdgesCypher
)

// cloudResourceContainerImageCypherTypeByInput maps closed raw/source
// relationship_type values to canonical graph relationship tokens.
var cloudResourceContainerImageCypherTypeByInput = map[string]string{
	"lambda_function_uses_image": string(edgetype.AWSLambdaFunctionUsesImage),
	string(edgetype.RunsImage):   string(edgetype.RunsImage),
}

var cloudResourceContainerImageRelationshipVocabulary = map[string]struct{}{
	"lambda_function_uses_image": {},
	string(edgetype.RunsImage):   {},
}

var cloudResourceContainerImageTypeDescriptions = map[string]string{
	string(edgetype.AWSLambdaFunctionUsesImage): "Lambda-function to container-image attachment (CloudResourceContainerImageEdgeWriter in cloud/aws/image/container_edge_writer.go)",
	string(edgetype.RunsImage):                  "Running ECS task to digest-resolved container-image attachment (CloudResourceContainerImageEdgeWriter in cloud/aws/image/container_edge_writer.go)",
}

// CloudResourceContainerImageRelationshipTypes returns the closed set of graph
// relationship types this writer can emit, derived from the same mapping used
// by its write and retract templates.
func CloudResourceContainerImageRelationshipTypes() map[string]string {
	out := make(map[string]string, len(cloudResourceContainerImageTypeDescriptions))
	for relType, desc := range cloudResourceContainerImageTypeDescriptions {
		out[relType] = desc
	}
	return out
}

const canonicalCloudResourceContainerImageEdgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:ContainerImage {uid: row.target_uid})
MERGE (source)-[rel:%s]->(target)
SET rel.relationship_type = row.relationship_type,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

const retractCloudResourceContainerImageEdgesCypher = `MATCH (:CloudResource)-[rel:AWS_lambda_function_uses_image|RUNS_IMAGE]->(:ContainerImage)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// CloudResourceContainerImageEdgeWriter materializes resolved AWS Lambda and
// ECS running-task container-image attachments into canonical CloudResource ->
// ContainerImage edges (issues #5450, #12221).
type CloudResourceContainerImageEdgeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewCloudResourceContainerImageEdgeWriter returns a
// CloudResourceContainerImageEdgeWriter backed by the given Executor. A
// batchSize of 0 or less uses DefaultBatchSize (500).
func NewCloudResourceContainerImageEdgeWriter(executor sourcecypher.Executor, batchSize int) *CloudResourceContainerImageEdgeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &CloudResourceContainerImageEdgeWriter{executor: executor, batchSize: batchSize}
}

// WriteCloudResourceContainerImageEdges upserts CloudResource ->
// ContainerImage edges for the given resolved rows using batched
// MATCH-MATCH-MERGE statements grouped by graph relationship type.
func (w *CloudResourceContainerImageEdgeWriter) WriteCloudResourceContainerImageEdges(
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
		return fmt.Errorf("cloud resource container image edge writer executor is required")
	}

	grouped := make(map[string][]map[string]any, len(cloudResourceContainerImageCypherTypeByInput))
	for _, row := range rows {
		rawType, err := validateCloudResourceContainerImageRelationshipType(row)
		if err != nil {
			return err
		}
		cypherType, ok := cloudResourceContainerImageCypherTypeByInput[rawType]
		if !ok {
			return fmt.Errorf("unsupported cloud resource container image relationship_type %q", rawType)
		}
		grouped[cypherType] = append(grouped[cypherType], sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	cypherTypes := make([]string, 0, len(grouped))
	for cypherType := range grouped {
		cypherTypes = append(cypherTypes, cypherType)
	}
	sort.Strings(cypherTypes)

	stmts := make([]sourcecypher.Statement, 0, len(cypherTypes))
	for _, cypherType := range cypherTypes {
		cypher := fmt.Sprintf(canonicalCloudResourceContainerImageEdgeUpsertCypherFormat, cypherType)
		label := strings.ToUpper(cypherType)
		batchStmts := sourcecypher.BuildBatchedStatements(cypher, grouped[cypherType], w.batchSize)
		for index := range batchStmts {
			batchRows := batchStmts[index].Parameters["rows"].([]map[string]any)
			batchStmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseCloudResourceContainerImageEdge
			batchStmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = label
			batchStmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
				"edge=%s rows=%d",
				label,
				len(batchRows),
			)
		}
		stmts = append(stmts, batchStmts...)
	}

	return w.dispatch(ctx, stmts)
}

// RetractCloudResourceContainerImageEdges removes this reducer's AWS
// cloud-image edges for the given scopes before a fresh generation reprojects
// them. It is a no-op for an empty scope set (e.g. an empty generation). The
// delete is scoped to the reducer's evidence_source and never touches
// CloudResource or ContainerImage nodes.
func (w *CloudResourceContainerImageEdgeWriter) RetractCloudResourceContainerImageEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud resource container image edge writer executor is required")
	}

	label := strings.ToUpper(string(edgetype.AWSLambdaFunctionUsesImage)) + "|" + string(edgetype.RunsImage)
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    retractCloudResourceContainerImageEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseCloudResourceContainerImageEdge,
			sourcecypher.StatementMetadataEntityLabelKey: label,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				label,
				len(scopeIDs),
				generationID,
			),
		},
	}

	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

// validateCloudResourceContainerImageRelationshipType screens a row's
// relationship_type against the closed vocabulary and static-token character
// class before selecting its target relationship type.
func validateCloudResourceContainerImageRelationshipType(row map[string]any) (string, error) {
	return sourcecypher.ValidateStaticGraphToken(
		row, "relationship_type", cloudResourceContainerImageRelationshipVocabulary,
		"cloud resource container image relationship_type",
	)
}

// dispatch runs the prepared statements as one atomic group when the executor
// supports grouping, otherwise sequentially. Transient backend errors are
// classified retryable so the durable reducer queue can re-run the idempotent
// batch.
func (w *CloudResourceContainerImageEdgeWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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

// dispatchRetract routes retract statements through sequential Execute calls,
// never ExecuteGroup, mirroring CloudResourceEdgeWriter.dispatchRetract and
// IAMCanAssumeEdgeWriter.dispatchRetract: on the pinned NornicDB v1.1.11 a
// DELETE dispatched through a managed transaction (ExecuteGroup) under-applies
// even for a single statement (docs/internal/nornicdb/nornicdb-pitfalls.md).
func (w *CloudResourceContainerImageEdgeWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
