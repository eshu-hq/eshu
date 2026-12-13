// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// PhaseCrossStack identifies cross-stack Terraform/cloud projection statements.
	PhaseCrossStack = "terraform_state_cross_stack_edge"

	// EdgeLabelAppliedFromModule is the bounded entity-label tag for APPLIED_FROM_MODULE.
	EdgeLabelAppliedFromModule = "APPLIED_FROM_MODULE"
	// EdgeLabelReadsRemoteState is the bounded entity-label tag for READS_REMOTE_STATE.
	EdgeLabelReadsRemoteState = "READS_REMOTE_STATE"
	// EdgeLabelReadsCloudResource is the bounded entity-label tag for READS_CLOUD_RESOURCE.
	EdgeLabelReadsCloudResource = "READS_CLOUD_RESOURCE"
	// EdgeLabelTagCorrelatedWith is the bounded entity-label tag for TAG_CORRELATED_WITH.
	EdgeLabelTagCorrelatedWith = "TAG_CORRELATED_WITH"

	// EvidenceSourceCrossStack identifies cross-stack module, data-source, and
	// remote-state edges materialized in Phase 2 (strictly distinct from
	// Phase 1 `reducer/tfstate-cloud`).
	EvidenceSourceCrossStack = "reducer/tfstate-cross-stack"
	// EvidenceSourceTagCorrelation identifies normalized tag-candidate edges
	// materialized in Phase 2 (`TAG_CORRELATED_WITH`).
	EvidenceSourceTagCorrelation = "reducer/tag-correlation"

	upsertAppliedFromModuleEdgesCypher = `UNWIND $rows AS row
MATCH (source:TerraformStateResource {uid: row.source_uid})
MATCH (target:TerraformModule {uid: row.target_uid})
MERGE (source)-[rel:APPLIED_FROM_MODULE]->(target)
SET rel.provenance_tier = 'cross_stack_module',
    rel.module_address = row.module_address,
    rel.module_source = row.module_source,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

	retractAppliedFromModuleEdgesCypher = `MATCH (:TerraformStateResource)-[rel:APPLIED_FROM_MODULE]->(:TerraformModule)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

	upsertReadsRemoteStateEdgesCypher = `UNWIND $rows AS row
MATCH (source:TerraformStateResource {uid: row.source_uid})
MATCH (target:TerraformBackend {uid: row.target_uid})
MERGE (source)-[rel:READS_REMOTE_STATE]->(target)
SET rel.provenance_tier = 'cross_stack_remote_state',
    rel.backend_kind = row.backend_kind,
    rel.locator_hash = row.locator_hash,
    rel.output_names = row.output_names,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

	retractReadsRemoteStateEdgesCypher = `MATCH (:TerraformStateResource)-[rel:READS_REMOTE_STATE]->(:TerraformBackend)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

	upsertReadsCloudResourceEdgesCypher = `UNWIND $rows AS row
MATCH (source:TerraformStateResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:READS_CLOUD_RESOURCE]->(target)
SET rel.provenance_tier = 'data_source_read',
    rel.data_source_type = row.data_source_type,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

	retractReadsCloudResourceEdgesCypher = `MATCH (:TerraformStateResource)-[rel:READS_CLOUD_RESOURCE]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

	upsertTagCorrelatedWithEdgesCypher = `UNWIND $rows AS row
MATCH (source:TerraformStateResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:TAG_CORRELATED_WITH]->(target)
SET rel.provenance_tier = 'tag_candidate',
    rel.matched_tag_keys = row.matched_tag_keys,
    rel.normalized_tag_signature = row.normalized_tag_signature,
    rel.match_cardinality = row.match_cardinality,
    rel.confidence = row.confidence,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

	retractTagCorrelatedWithEdgesCypher = `MATCH (:TerraformStateResource)-[rel:TAG_CORRELATED_WITH]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`
)

const (
	// UpsertAppliedFromModuleEdgesCypher is the batched Cypher write template for APPLIED_FROM_MODULE edges.
	UpsertAppliedFromModuleEdgesCypher = upsertAppliedFromModuleEdgesCypher
	// RetractAppliedFromModuleEdgesCypher is the scoped Cypher delete template for APPLIED_FROM_MODULE edges.
	RetractAppliedFromModuleEdgesCypher = retractAppliedFromModuleEdgesCypher
	// UpsertReadsRemoteStateEdgesCypher is the batched Cypher write template for READS_REMOTE_STATE edges.
	UpsertReadsRemoteStateEdgesCypher = upsertReadsRemoteStateEdgesCypher
	// RetractReadsRemoteStateEdgesCypher is the scoped Cypher delete template for READS_REMOTE_STATE edges.
	RetractReadsRemoteStateEdgesCypher = retractReadsRemoteStateEdgesCypher
	// UpsertReadsCloudResourceEdgesCypher is the batched Cypher write template for READS_CLOUD_RESOURCE edges.
	UpsertReadsCloudResourceEdgesCypher = upsertReadsCloudResourceEdgesCypher
	// RetractReadsCloudResourceEdgesCypher is the scoped Cypher delete template for READS_CLOUD_RESOURCE edges.
	RetractReadsCloudResourceEdgesCypher = retractReadsCloudResourceEdgesCypher
	// UpsertTagCorrelatedWithEdgesCypher is the batched Cypher write template for TAG_CORRELATED_WITH edges.
	UpsertTagCorrelatedWithEdgesCypher = upsertTagCorrelatedWithEdgesCypher
	// RetractTagCorrelatedWithEdgesCypher is the scoped Cypher delete template for TAG_CORRELATED_WITH edges.
	RetractTagCorrelatedWithEdgesCypher = retractTagCorrelatedWithEdgesCypher
)

var (
	appliedFromModuleResolutionVocabulary = map[string]struct{}{
		"module_address_exact": {},
		"module_source_exact":  {},
		"state_anchor":         {},
	}
	readsRemoteStateResolutionVocabulary = map[string]struct{}{
		"locator_hash_exact":   {},
		"backend_config_exact": {},
		// unique_key_fallback: the HCL read's bucket was unresolved and
		// exactly one other repository owns the (backend_kind, key) pair
		// (issue #12701).
		"unique_key_fallback": {},
	}
	readsCloudResourceResolutionVocabulary = map[string]struct{}{
		"arn_exact":    {},
		"id_exact":     {},
		"anchor_exact": {},
	}
	tagCorrelatedResolutionVocabulary = map[string]struct{}{
		"normalized_tag_exact":     {},
		"normalized_tag_multi_key": {},
	}
)

// CrossStackEdgeWriter materializes and retracts Phase 2 cross-stack Terraform
// and normalized tag-correlation edges without altering Phase 1 APPLIED_AS
// provenance or fabricating missing nodes.
type CrossStackEdgeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewCrossStackEdgeWriter returns a CrossStackEdgeWriter backed by executor.
// Non-positive batchSize defaults to sourcecypher.DefaultBatchSize.
func NewCrossStackEdgeWriter(executor sourcecypher.Executor, batchSize int) *CrossStackEdgeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &CrossStackEdgeWriter{executor: executor, batchSize: batchSize}
}

// WriteAppliedFromModuleEdges upserts (:TerraformStateResource)-[:APPLIED_FROM_MODULE]->(:TerraformModule) edges.
func (w *CrossStackEdgeWriter) WriteAppliedFromModuleEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if evidenceSource != EvidenceSourceCrossStack {
		return fmt.Errorf("applied_from_module evidence_source = %q, want %q", evidenceSource, EvidenceSourceCrossStack)
	}
	return w.writeEdges(ctx, rows, scopeID, generationID, evidenceSource, EdgeLabelAppliedFromModule, upsertAppliedFromModuleEdgesCypher, func(row map[string]any) error {
		if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", appliedFromModuleResolutionVocabulary, "applied_from_module resolution_mode"); err != nil {
			return err
		}
		if strings.TrimSpace(stringValue(row["module_address"])) == "" {
			return fmt.Errorf("applied_from_module row requires module_address")
		}
		return requireEndpoints(row)
	})
}

// RetractAppliedFromModuleEdges deletes prior APPLIED_FROM_MODULE edges scoped by scopeIDs and evidenceSource.
func (w *CrossStackEdgeWriter) RetractAppliedFromModuleEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.retractEdges(ctx, scopeIDs, generationID, evidenceSource, EdgeLabelAppliedFromModule, retractAppliedFromModuleEdgesCypher)
}

// WriteReadsRemoteStateEdges upserts (:TerraformStateResource)-[:READS_REMOTE_STATE]->(:TerraformBackend) edges.
func (w *CrossStackEdgeWriter) WriteReadsRemoteStateEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if evidenceSource != EvidenceSourceCrossStack {
		return fmt.Errorf("reads_remote_state evidence_source = %q, want %q", evidenceSource, EvidenceSourceCrossStack)
	}
	return w.writeEdges(ctx, rows, scopeID, generationID, evidenceSource, EdgeLabelReadsRemoteState, upsertReadsRemoteStateEdgesCypher, func(row map[string]any) error {
		if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", readsRemoteStateResolutionVocabulary, "reads_remote_state resolution_mode"); err != nil {
			return err
		}
		if strings.TrimSpace(stringValue(row["backend_kind"])) == "" || strings.TrimSpace(stringValue(row["locator_hash"])) == "" {
			return fmt.Errorf("reads_remote_state row requires backend_kind and locator_hash")
		}
		return requireEndpoints(row)
	})
}

// RetractReadsRemoteStateEdges deletes prior READS_REMOTE_STATE edges scoped by scopeIDs and evidenceSource.
func (w *CrossStackEdgeWriter) RetractReadsRemoteStateEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.retractEdges(ctx, scopeIDs, generationID, evidenceSource, EdgeLabelReadsRemoteState, retractReadsRemoteStateEdgesCypher)
}

// WriteReadsCloudResourceEdges upserts (:TerraformStateResource)-[:READS_CLOUD_RESOURCE]->(:CloudResource) edges.
func (w *CrossStackEdgeWriter) WriteReadsCloudResourceEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if evidenceSource != EvidenceSourceCrossStack {
		return fmt.Errorf("reads_cloud_resource evidence_source = %q, want %q", evidenceSource, EvidenceSourceCrossStack)
	}
	return w.writeEdges(ctx, rows, scopeID, generationID, evidenceSource, EdgeLabelReadsCloudResource, upsertReadsCloudResourceEdgesCypher, func(row map[string]any) error {
		if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", readsCloudResourceResolutionVocabulary, "reads_cloud_resource resolution_mode"); err != nil {
			return err
		}
		if strings.TrimSpace(stringValue(row["data_source_type"])) == "" {
			return fmt.Errorf("reads_cloud_resource row requires data_source_type")
		}
		return requireEndpoints(row)
	})
}

// RetractReadsCloudResourceEdges deletes prior READS_CLOUD_RESOURCE edges scoped by scopeIDs and evidenceSource.
func (w *CrossStackEdgeWriter) RetractReadsCloudResourceEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.retractEdges(ctx, scopeIDs, generationID, evidenceSource, EdgeLabelReadsCloudResource, retractReadsCloudResourceEdgesCypher)
}

// WriteTagCorrelatedWithEdges upserts (:TerraformStateResource)-[:TAG_CORRELATED_WITH]->(:CloudResource)
// candidate edges backed by per-cloud-intent-scope 1:1 bipartite canonical tag
// matching (match_cardinality="unique", confidence < 0.80).
func (w *CrossStackEdgeWriter) WriteTagCorrelatedWithEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if evidenceSource != EvidenceSourceTagCorrelation {
		return fmt.Errorf("tag_correlated_with evidence_source = %q, want %q", evidenceSource, EvidenceSourceTagCorrelation)
	}
	return w.writeEdges(ctx, rows, scopeID, generationID, evidenceSource, EdgeLabelTagCorrelatedWith, upsertTagCorrelatedWithEdgesCypher, func(row map[string]any) error {
		if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", tagCorrelatedResolutionVocabulary, "tag_correlated_with resolution_mode"); err != nil {
			return err
		}
		if strings.TrimSpace(stringValue(row["match_cardinality"])) != "unique" {
			return fmt.Errorf("tag_correlated_with match_cardinality must be unique")
		}
		conf, ok := floatValue(row["confidence"])
		if !ok || conf <= 0 || conf >= 0.80 {
			return fmt.Errorf("tag_correlated_with confidence = %v, want in (0, 0.80)", row["confidence"])
		}
		if strings.TrimSpace(stringValue(row["normalized_tag_signature"])) == "" {
			return fmt.Errorf("tag_correlated_with row requires normalized_tag_signature")
		}
		return requireEndpoints(row)
	})
}

// RetractTagCorrelatedWithEdges deletes prior TAG_CORRELATED_WITH edges scoped by scopeIDs and evidenceSource.
func (w *CrossStackEdgeWriter) RetractTagCorrelatedWithEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.retractEdges(ctx, scopeIDs, generationID, evidenceSource, EdgeLabelTagCorrelatedWith, retractTagCorrelatedWithEdgesCypher)
}

func (w *CrossStackEdgeWriter) writeEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
	edgeLabel string,
	cypherTemplate string,
	validate func(map[string]any) error,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("tfstate cross-stack edge writer executor is required")
	}

	dedup := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		if err := validate(row); err != nil {
			return err
		}
		cloned := sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		})
		key := stringValue(cloned["source_uid"]) + "|" + stringValue(cloned["target_uid"])
		dedup[key] = cloned
	}

	keys := make([]string, 0, len(dedup))
	for k := range dedup {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	annotated := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		annotated = append(annotated, dedup[k])
	}

	stmts := sourcecypher.BuildBatchedStatements(cypherTemplate, annotated, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = PhaseCrossStack
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = edgeLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s rows=%d",
			edgeLabel,
			len(batchRows),
		)
	}
	if grouped, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := grouped.ExecuteGroup(ctx, stmts); err != nil {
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

func (w *CrossStackEdgeWriter) retractEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
	edgeLabel string,
	cypherTemplate string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("tfstate cross-stack edge writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    cypherTemplate,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       PhaseCrossStack,
			sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				edgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	if err := w.executor.Execute(ctx, stmt); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}

func requireEndpoints(row map[string]any) error {
	if strings.TrimSpace(stringValue(row["source_uid"])) == "" || strings.TrimSpace(stringValue(row["target_uid"])) == "" {
		return fmt.Errorf("edge row requires non-empty source_uid and target_uid")
	}
	return nil
}

func stringValue(raw any) string {
	s, _ := raw.(string)
	return s
}

func floatValue(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	default:
		return 0, false
	}
}
