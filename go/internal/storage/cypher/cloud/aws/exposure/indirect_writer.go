// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// IndirectExposureEvidenceSource stamps indirect-exposure edges and node properties.
	IndirectExposureEvidenceSource = "reducer/indirect-exposure"

	canonicalPhaseIndirectExposureEdge = "indirect_exposure_edges"
	canonicalPhaseIndirectExposureNode = "indirect_exposure_nodes"
	indirectExposureEdgeLabel          = "EXPOSED_VIA"
	indirectExposureNodeLabel          = "CloudResource"
)

// IndirectExposureEdgeUpsertCypher upserts EXPOSED_VIA edges from backend to entry-point CloudResource nodes.
const IndirectExposureEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (backend:CloudResource {uid: row.backend_uid})
MATCH (entry:CloudResource {uid: row.entry_point_uid})
MERGE (backend)-[rel:EXPOSED_VIA]->(entry)
SET rel.exposure_mode = row.exposure_mode,
    rel.via_uids = row.via_uids,
    rel.hop_count = row.hop_count,
    rel.port = row.port,
    rel.protocol = row.protocol,
    rel.waf_posture = row.waf_posture,
    rel.origin_bypass_risk = row.origin_bypass_risk,
    rel.resolution_mode = row.resolution_mode,
    rel.source_fact_ids = row.source_fact_ids,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractIndirectExposureEdgesCypher removes prior-generation indirect-exposure EXPOSED_VIA edges owned by scope_ids and evidence_source.
const RetractIndirectExposureEdgesCypher = `MATCH (backend:CloudResource)-[rel:EXPOSED_VIA]->(entry:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// RetractScopeIndirectExposureEdgesCypher removes all scoped EXPOSED_VIA edges regardless of generation_id
// before rewriting a same-generation recommit or completion wake.
const RetractScopeIndirectExposureEdgesCypher = `MATCH (backend:CloudResource)-[rel:EXPOSED_VIA]->(entry:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// CanonicalExposureSynthesisCypher synthesizes canonical exposure_tier and
// deduplicated open_internet_ports from disjoint direct (ec2_direct_*) and
// indirect (indirect_*) component properties using pure dialect-safe Cypher
// (no CALL {} correlated subquery).
const CanonicalExposureSynthesisCypher = `WITH resource,
     CASE resource.ec2_direct_exposure_tier
       WHEN 'PUBLIC-DIRECT+REACHABLE' THEN 6
       WHEN 'PUBLIC-VIA-LB+REACHABLE' THEN 5
       WHEN 'PUBLIC-VIA-LB' THEN 4
       WHEN 'PUBLIC-IP-NOT-OPEN' THEN 3
       WHEN 'PRIVATE' THEN 2
       WHEN 'UNUSED_IN_RUNTIME' THEN 1
       ELSE 0
     END AS direct_rank,
     CASE resource.indirect_exposure_tier
       WHEN 'PUBLIC-DIRECT+REACHABLE' THEN 6
       WHEN 'PUBLIC-VIA-LB+REACHABLE' THEN 5
       WHEN 'PUBLIC-VIA-LB' THEN 4
       WHEN 'PUBLIC-IP-NOT-OPEN' THEN 3
       WHEN 'PRIVATE' THEN 2
       WHEN 'UNUSED_IN_RUNTIME' THEN 1
       ELSE 0
     END AS indirect_rank
WITH resource,
     CASE
       WHEN direct_rank = 0 AND indirect_rank = 0 THEN null
       WHEN direct_rank >= indirect_rank THEN resource.ec2_direct_exposure_tier
       ELSE resource.indirect_exposure_tier
     END AS canonical_tier,
     reduce(acc = [], p IN coalesce(resource.ec2_direct_open_internet_ports, []) + coalesce(resource.indirect_open_internet_ports, []) |
       CASE WHEN p IS NULL OR p IN acc THEN acc ELSE acc + p END
     ) AS merged_ports
SET resource.exposure_tier = canonical_tier,
    resource.open_internet_ports = CASE WHEN canonical_tier IS NULL THEN null ELSE merged_ports END`

// IndirectExposureNodeUpsertCypher updates disjoint indirect_exposure_* component
// properties and synthesizes canonical exposure_tier / open_internet_ports from
// (ec2_direct_*, indirect_*) on pre-existing CloudResource nodes.
const IndirectExposureNodeUpsertCypher = `UNWIND $rows AS row
MERGE (resource:CloudResource {uid: row.uid})
SET resource.indirectly_exposed = row.indirectly_exposed,
    resource.indirect_exposure_state = row.state,
    resource.indirect_exposure_reason = row.reason,
    resource.indirect_exposure_entry_point_uid = row.entry_point_uid,
    resource.indirect_exposure_hop_count = row.hop_count,
    resource.indirect_exposure_via_uids = row.via_uids,
    resource.indirect_exposure_waf_posture = row.waf_posture,
    resource.indirect_exposure_origin_bypass_risk = row.origin_bypass_risk,
    resource.indirect_exposure_tier = CASE WHEN row.exposure_tier IS NULL OR row.exposure_tier = '' THEN null ELSE row.exposure_tier END,
    resource.indirect_open_internet_ports = coalesce(row.open_internet_ports, []),
    resource.indirect_exposure_scope_id = row.scope_id,
    resource.indirect_exposure_generation_id = row.generation_id,
    resource.indirect_exposure_evidence_source = row.evidence_source,
    resource.indirect_exposure_source_fact_id = row.source_fact_id
` + CanonicalExposureSynthesisCypher

// RetractIndirectExposureNodesCypher removes prior-generation indirect_exposure_*
// component properties owned by scope_ids and evidence_source and re-synthesizes
// canonical exposure_tier / open_internet_ports so surviving ec2_direct_* state is preserved.
const RetractIndirectExposureNodesCypher = `MATCH (candidate:CloudResource)
WHERE candidate.indirect_exposure_scope_id IN $scope_ids
  AND candidate.indirect_exposure_evidence_source = $evidence_source
  AND coalesce(candidate.indirect_exposure_generation_id, '') <> $generation_id
WITH candidate.uid AS uid
MATCH (resource:CloudResource {uid: uid})
REMOVE resource.indirectly_exposed,
       resource.indirect_exposure_state,
       resource.indirect_exposure_reason,
       resource.indirect_exposure_entry_point_uid,
       resource.indirect_exposure_hop_count,
       resource.indirect_exposure_via_uids,
       resource.indirect_exposure_waf_posture,
       resource.indirect_exposure_origin_bypass_risk,
       resource.indirect_exposure_tier,
       resource.indirect_open_internet_ports,
       resource.indirect_exposure_scope_id,
       resource.indirect_exposure_generation_id,
       resource.indirect_exposure_evidence_source,
       resource.indirect_exposure_source_fact_id
` + CanonicalExposureSynthesisCypher

// RetractScopeIndirectExposureNodesCypher removes all scoped indirect_exposure_*
// component properties regardless of generation_id before rewriting a same-generation
// recommit or completion wake, and re-synthesizes canonical exposure_tier / open_internet_ports.
const RetractScopeIndirectExposureNodesCypher = `MATCH (candidate:CloudResource)
WHERE candidate.indirect_exposure_scope_id IN $scope_ids
  AND candidate.indirect_exposure_evidence_source = $evidence_source
WITH candidate.uid AS uid
MATCH (resource:CloudResource {uid: uid})
REMOVE resource.indirectly_exposed,
       resource.indirect_exposure_state,
       resource.indirect_exposure_reason,
       resource.indirect_exposure_entry_point_uid,
       resource.indirect_exposure_hop_count,
       resource.indirect_exposure_via_uids,
       resource.indirect_exposure_waf_posture,
       resource.indirect_exposure_origin_bypass_risk,
       resource.indirect_exposure_tier,
       resource.indirect_open_internet_ports,
       resource.indirect_exposure_scope_id,
       resource.indirect_exposure_generation_id,
       resource.indirect_exposure_evidence_source,
       resource.indirect_exposure_source_fact_id
` + CanonicalExposureSynthesisCypher

// IndirectExposureWriter persists and retracts indirect public exposure EXPOSED_VIA edges and CloudResource node properties.
type IndirectExposureWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
}

// NewIndirectExposureWriter constructs an indirect exposure graph writer.
func NewIndirectExposureWriter(executor sourcecypher.Executor, reader sourcecypher.PostureExistenceReader, batchSize int) *IndirectExposureWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &IndirectExposureWriter{executor: executor, reader: reader, batchSize: batchSize}
}

// WriteIndirectExposureEdges upserts batched EXPOSED_VIA edges between existing CloudResource nodes.
func (w *IndirectExposureWriter) WriteIndirectExposureEdges(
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
		return fmt.Errorf("indirect exposure edge writer executor is required")
	}
	annotated := annotateIndirectExposureRows(rows, scopeID, generationID, evidenceSource)
	stmts := buildIndirectExposureBatches(
		IndirectExposureEdgeUpsertCypher,
		annotated,
		w.batchSize,
		canonicalPhaseIndirectExposureEdge,
		indirectExposureEdgeLabel,
		"edge=EXPOSED_VIA",
	)
	return w.dispatch(ctx, stmts)
}

// RetractIndirectExposureEdges retracts scoped EXPOSED_VIA edges sequentially.
func (w *IndirectExposureWriter) RetractIndirectExposureEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("indirect exposure edge writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractIndirectExposureEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIndirectExposureEdge,
			sourcecypher.StatementMetadataEntityLabelKey: indirectExposureEdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				indirectExposureEdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

// RetractScopeIndirectExposureEdges retracts all scoped EXPOSED_VIA edges sequentially
// regardless of generation_id before a same-generation refresh rewrite.
func (w *IndirectExposureWriter) RetractScopeIndirectExposureEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("indirect exposure edge writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractScopeIndirectExposureEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIndirectExposureEdge,
			sourcecypher.StatementMetadataEntityLabelKey: indirectExposureEdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract_scope scopes=%d generation=%s",
				indirectExposureEdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

// WriteIndirectExposureNodes updates disjoint indirect_exposure_* properties on confirmed CloudResource nodes.
func (w *IndirectExposureWriter) WriteIndirectExposureNodes(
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
		return fmt.Errorf("indirect exposure node writer executor is required")
	}
	annotated := annotateIndirectExposureRows(rows, scopeID, generationID, evidenceSource)
	confirmed, err := sourcecypher.FilterRowsToExistingCloudResourceUIDs(ctx, w.reader, annotated)
	if err != nil {
		return fmt.Errorf("confirm indirect exposure CloudResource existence: %w", err)
	}
	if len(confirmed) == 0 {
		return nil
	}
	stmts := buildIndirectExposureBatches(
		IndirectExposureNodeUpsertCypher,
		confirmed,
		w.batchSize,
		canonicalPhaseIndirectExposureNode,
		indirectExposureNodeLabel,
		"node=CloudResource(indirect_exposure)",
	)
	return w.dispatch(ctx, stmts)
}

// RetractIndirectExposureNodes removes indirect_exposure_* properties sequentially without deleting nodes.
func (w *IndirectExposureWriter) RetractIndirectExposureNodes(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("indirect exposure node writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractIndirectExposureNodesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"generation_id":                              generationID,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIndirectExposureNode,
			sourcecypher.StatementMetadataEntityLabelKey: indirectExposureNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s(indirect_exposure) retract scopes=%d generation=%s",
				indirectExposureNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

// RetractScopeIndirectExposureNodes removes all scoped indirect_exposure_* properties sequentially
// regardless of generation_id without deleting nodes before a same-generation refresh rewrite.
func (w *IndirectExposureWriter) RetractScopeIndirectExposureNodes(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("indirect exposure node writer executor is required")
	}
	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractScopeIndirectExposureNodesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseIndirectExposureNode,
			sourcecypher.StatementMetadataEntityLabelKey: indirectExposureNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node=%s(indirect_exposure) retract_scope scopes=%d generation=%s",
				indirectExposureNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

func annotateIndirectExposureRows(rows []map[string]any, scopeID, generationID, evidenceSource string) []map[string]any {
	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}
	return annotated
}

func buildIndirectExposureBatches(
	cypherText string,
	rows []map[string]any,
	batchSize int,
	phase string,
	entityLabel string,
	summaryPrefix string,
) []sourcecypher.Statement {
	stmts := sourcecypher.BuildBatchedStatements(cypherText, rows, batchSize)
	for index := range stmts {
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = entityLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf("%s rows=%d", summaryPrefix, len(batchRows))
	}
	return stmts
}

func (w *IndirectExposureWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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

// dispatchRetract runs retract statements sequentially through Execute, never
// ExecuteGroup, because grouped DELETE/REMOVE statements can under-apply on
// NornicDB v1.1.11.
func (w *IndirectExposureWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
