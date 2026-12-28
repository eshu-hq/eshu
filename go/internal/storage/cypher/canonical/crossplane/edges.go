// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"fmt"
)

// Phase names the Crossplane Claim -> XRD SATISFIED_BY edge projection phase
// for grouped-backend statement metadata and diagnostics.
const Phase = "crossplane_satisfied_by_edge"

// EdgeLabel and ImplementsEdgeLabel are the closed relationship types this
// writer produces, doubling as the bounded entity-label tags for statement
// metadata and the edge-projection counter dimension.
const (
	EdgeLabel           = "SATISFIED_BY"
	ImplementsEdgeLabel = "IMPLEMENTS"
)

// EvidenceSource tags Crossplane correlation edges written by this reducer
// domain so the prior-generation retract path scopes its delete to this
// writer's edges and never touches an edge owned by another writer.
const EvidenceSource = "reducer/crossplane-satisfied-by"

// SatisfiedByEdgeUpsertCypher batches SATISFIED_BY edge upserts between an
// already-materialized K8sResource node (the Claim or direct XR) and the
// CrossplaneXRD node it resolved against. Two MATCHes precede the MERGE so a
// row whose Claim or XRD node is absent produces no edge and no fabricated
// node — the edge self-heals on a later generation once both endpoints commit.
const SatisfiedByEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (claim:K8sResource {uid: row.claim_uid})
MATCH (xrd:CrossplaneXRD {uid: row.xrd_uid})
MERGE (claim)-[rel:SATISFIED_BY]->(xrd)
SET rel.resolution_mode = row.resolution_mode,
    rel.claim_group = row.claim_group,
    rel.claim_kind = row.claim_kind,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CompositionImplementsEdgeUpsertCypher batches IMPLEMENTS edge upserts
// between an already-materialized CrossplaneComposition node and the
// CrossplaneXRD node whose composite type it implements (#13461).
const CompositionImplementsEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (comp:CrossplaneComposition {uid: row.claim_uid})
MATCH (xrd:CrossplaneXRD {uid: row.xrd_uid})
MERGE (comp)-[rel:IMPLEMENTS]->(xrd)
SET rel.resolution_mode = row.resolution_mode,
    rel.claim_group = row.claim_group,
    rel.claim_kind = row.claim_kind,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractSatisfiedByEdgesCypher removes this reducer's K8sResource ->
// CrossplaneXRD edges for a set of scopes before a fresh generation
// reprojects them. The alternation names the full writer vocabulary so the
// materialized-edge retract drift guard pins both relationship types.
const RetractSatisfiedByEdgesCypher = `MATCH (:K8sResource)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// RetractCompositionImplementsEdgesCypher removes this reducer's
// CrossplaneComposition -> CrossplaneXRD edges for a set of scopes before a
// fresh generation reprojects them (#13461).
const RetractCompositionImplementsEdgesCypher = `MATCH (:CrossplaneComposition)-[rel:IMPLEMENTS|SATISFIED_BY]->(:CrossplaneXRD)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// writeReasons is the single source of truth for the relationship types
// this writer accepts, mirroring sqlRelationshipWriteReasons
// (edge/writer/sql.go). Each reason cites its owning template constant in
// canonical/crossplane/edges.go for the multi-type direct registry guard.
var writeReasons = map[string]string{
	"SATISFIED_BY": "Crossplane Claim or direct Composite Resource (K8sResource) resolved against exactly one CrossplaneXRD by (group, kind) == (spec.group, spec.claimNames.kind) or (spec.group, spec.names.kind) (SatisfiedByEdgeUpsertCypher in canonical/crossplane/edges.go)",
	"IMPLEMENTS":   "CrossplaneComposition resolved against exactly one CrossplaneXRD by (composite_api_version group, composite_kind) == (spec.group, spec.names.kind) (CompositionImplementsEdgeUpsertCypher in canonical/crossplane/edges.go)",
}

// MaterializedEdgeTypes returns a defensive copy of writeReasons: the graph
// relationship types the Crossplane edge writer actually accepts, mapped to
// the write reason recorded on each MERGEd edge. Mirrors
// SQLRelationshipMaterializedEdgeTypes and the canonical/flux leaf's
// MaterializedEdgeTypes.
//
// It returns a copy so a caller cannot mutate the package's source of truth.
func MaterializedEdgeTypes() map[string]string {
	out := make(map[string]string, len(writeReasons))
	for edgeType, reason := range writeReasons {
		out[edgeType] = reason
	}
	return out
}

// CloneRowsWithScope returns a copy of rows with scopeID, generationID, and
// evidenceSource injected onto every row as scope_id / generation_id /
// evidence_source. scope_id is what the prior-generation retract filters on
// (the endpoint nodes carry no reducer scope_id), so omitting it would make
// scope-scoped retract a silent no-op. The input maps are never mutated.
func CloneRowsWithScope(rows []map[string]any, scopeID, generationID, evidenceSource string) []map[string]any {
	cloned := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		clone := make(map[string]any, len(row)+3)
		for key, value := range row {
			clone[key] = value
		}
		clone["scope_id"] = scopeID
		clone["generation_id"] = generationID
		clone["evidence_source"] = evidenceSource
		cloned = append(cloned, clone)
	}
	return cloned
}

// BuildUpsertParts partitions scope-tagged row clones strictly by rel_type
// against the closed vocabulary {"SATISFIED_BY", "IMPLEMENTS"} and builds one
// batched MATCH-MATCH-MERGE upsert part per batch per relationship type. Any
// row with an unknown or missing rel_type fails closed with an error. A
// batchSize of 0 or less puts all rows of each type in a single part.
func BuildUpsertParts(rows []map[string]any, scopeID, generationID, evidenceSource string, batchSize int) ([]Part, error) {
	cloned := CloneRowsWithScope(rows, scopeID, generationID, evidenceSource)
	if len(cloned) == 0 {
		return nil, nil
	}
	var satisfiedByRows, implementsRows []map[string]any
	for i, row := range cloned {
		relType, _ := row["rel_type"].(string)
		switch relType {
		case EdgeLabel:
			satisfiedByRows = append(satisfiedByRows, row)
		case ImplementsEdgeLabel:
			implementsRows = append(implementsRows, row)
		default:
			return nil, fmt.Errorf("crossplane edge row %d has unsupported rel_type %q (want %q or %q)", i, relType, EdgeLabel, ImplementsEdgeLabel)
		}
	}

	var parts []Part
	appendBatches := func(cypher, label string, group []map[string]any) {
		if len(group) == 0 {
			return
		}
		step := batchSize
		if step <= 0 {
			step = len(group)
		}
		for start := 0; start < len(group); start += step {
			end := start + step
			if end > len(group) {
				end = len(group)
			}
			batch := group[start:end]
			parts = append(parts, Part{
				Cypher: cypher,
				Parameters: map[string]any{
					"rows":         batch,
					phaseKey:       Phase,
					entityLabelKey: label,
					summaryKey: fmt.Sprintf(
						"edge=%s rows=%d",
						label,
						len(batch),
					),
				},
			})
		}
	}
	appendBatches(SatisfiedByEdgeUpsertCypher, EdgeLabel, satisfiedByRows)
	appendBatches(CompositionImplementsEdgeUpsertCypher, ImplementsEdgeLabel, implementsRows)
	return parts, nil
}

// BuildRetractParts returns both statement-free retract parts that remove this
// writer's K8sResource -> CrossplaneXRD and CrossplaneComposition ->
// CrossplaneXRD edges for the given scopes before a fresh generation
// reprojects them. The root adapter dispatches both sequentially through
// Execute, never ExecuteGroup.
func BuildRetractParts(scopeIDs []string, generationID, evidenceSource string) []Part {
	return []Part{
		{
			Cypher:    RetractSatisfiedByEdgesCypher,
			IsRetract: true,
			Parameters: map[string]any{
				"scope_ids":       scopeIDs,
				"evidence_source": evidenceSource,
				phaseKey:          Phase,
				entityLabelKey:    EdgeLabel,
				summaryKey: fmt.Sprintf(
					"edge=%s retract scopes=%d generation=%s",
					EdgeLabel,
					len(scopeIDs),
					generationID,
				),
			},
		},
		{
			Cypher:    RetractCompositionImplementsEdgesCypher,
			IsRetract: true,
			Parameters: map[string]any{
				"scope_ids":       scopeIDs,
				"evidence_source": evidenceSource,
				phaseKey:          Phase,
				entityLabelKey:    ImplementsEdgeLabel,
				summaryKey: fmt.Sprintf(
					"edge=%s retract scopes=%d generation=%s",
					ImplementsEdgeLabel,
					len(scopeIDs),
					generationID,
				),
			},
		},
	}
}
