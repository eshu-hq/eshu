// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lateral

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	canonicalPhaseVPCLateralReachability = "canonical_vpc_lateral_reachability"
	vpcLateralReachabilityEdgeLabel      = string(edgetype.CanReachLaterally)
)

var vpcLateralRelationshipVocabulary = map[string]struct{}{
	string(edgetype.CanReachLaterally): {},
}

var vpcLateralScopeVocabulary = map[string]struct{}{
	"same_vpc":        {},
	"vpc_peering":     {},
	"transit_gateway": {},
	"vpc_endpoint":    {},
}

var vpcLateralResolutionVocabulary = map[string]struct{}{
	"sg_vpc_topology":       {},
	"sg_peering_topology":   {},
	"sg_tgw_topology":       {},
	"vpc_endpoint_topology": {},
}

var vpcLateralAuthPostureVocabulary = map[string]struct{}{
	"unauthenticated": {},
	"fgac_enabled":    {},
	"unknown":         {},
}

// CanonicalVPCLateralReachabilityEdgeUpsertCypher merges evaluated lateral
// reachability edges between already-materialized CloudResource nodes without
// ever fabricating missing nodes. Relationship identity is keyed strictly on
// (source, CAN_REACH_LATERALLY, target).
const CanonicalVPCLateralReachabilityEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:CAN_REACH_LATERALLY]->(target)
SET rel.protocols = row.protocols,
    rel.port_ranges = row.port_ranges,
    rel.reachability_scope = row.reachability_scope,
    rel.via_sg_uids = row.via_sg_uids,
    rel.via_rule_uids = row.via_rule_uids,
    rel.via_network_uids = row.via_network_uids,
    rel.target_auth_posture = row.target_auth_posture,
    rel.resolution_mode = row.resolution_mode,
    rel.confidence_tier = row.confidence_tier,
    rel.source_fact_ids = row.source_fact_ids,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractVPCLateralReachabilityEdgesCypher removes Phase 2 lateral
// reachability edges owned by this reducer's evidence_source across the
// target scopes before a fresh generation write.
const RetractVPCLateralReachabilityEdgesCypher = `MATCH (:CloudResource)-[rel:CAN_REACH_LATERALLY]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// VPCLateralReachabilityWriter materializes Phase 2 CAN_REACH_LATERALLY edges
// between existing CloudResource nodes via the shared Executor seam.
type VPCLateralReachabilityWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewVPCLateralReachabilityWriter builds a batched CAN_REACH_LATERALLY writer.
func NewVPCLateralReachabilityWriter(executor sourcecypher.Executor, batchSize int) *VPCLateralReachabilityWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &VPCLateralReachabilityWriter{executor: executor, batchSize: batchSize}
}

// WriteVPCLateralReachabilityEdges validates and writes a bounded batch of
// CAN_REACH_LATERALLY edge rows tagged with scope_id, generation_id, and
// evidence_source.
func (w *VPCLateralReachabilityWriter) WriteVPCLateralReachabilityEdges(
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
		return fmt.Errorf("vpc lateral reachability writer executor is required")
	}
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" || strings.TrimSpace(evidenceSource) == "" {
		return fmt.Errorf("scope_id, generation_id, and evidence_source are required for vpc lateral reachability edges")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if err := validateLateralRow(row); err != nil {
			return err
		}
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	stmts := sourcecypher.BuildBatchedStatements(CanonicalVPCLateralReachabilityEdgeUpsertCypher, annotated, w.batchSize)
	for i := range stmts {
		stmts[i].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseVPCLateralReachability
		stmts[i].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = vpcLateralReachabilityEdgeLabel
		stmts[i].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"edge=%s batch=%d/%d generation=%s",
			vpcLateralReachabilityEdgeLabel,
			i+1,
			len(stmts),
			generationID,
		)
	}
	return w.dispatch(ctx, stmts)
}

// RetractVPCLateralReachabilityEdges deletes prior-generation CAN_REACH_LATERALLY
// edges scoped to scopeIDs and evidenceSource.
func (w *VPCLateralReachabilityWriter) RetractVPCLateralReachabilityEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("vpc lateral reachability writer executor is required")
	}
	if strings.TrimSpace(evidenceSource) == "" {
		return fmt.Errorf("evidence_source is required for vpc lateral reachability edge retract")
	}

	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    RetractVPCLateralReachabilityEdgesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseVPCLateralReachability,
			sourcecypher.StatementMetadataEntityLabelKey: vpcLateralReachabilityEdgeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				vpcLateralReachabilityEdgeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}
	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

func validateLateralRow(row map[string]any) error {
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "relationship_type", vpcLateralRelationshipVocabulary, "vpc lateral relationship_type"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "reachability_scope", vpcLateralScopeVocabulary, "vpc lateral reachability_scope"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "resolution_mode", vpcLateralResolutionVocabulary, "vpc lateral resolution_mode"); err != nil {
		return err
	}
	if _, err := sourcecypher.ValidateStaticGraphToken(row, "target_auth_posture", vpcLateralAuthPostureVocabulary, "vpc lateral target_auth_posture"); err != nil {
		return err
	}
	for _, field := range []string{"source_uid", "target_uid", "confidence_tier"} {
		raw, ok := row[field].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			return fmt.Errorf("vpc lateral %s must be a non-empty string", field)
		}
	}
	return nil
}

func (w *VPCLateralReachabilityWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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
func (w *VPCLateralReachabilityWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
