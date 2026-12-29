// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"context"
	"fmt"
	"sort"
	"strings"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

// CypherExecutor executes parameterized Cypher write statements. Matches
// contractwrite.Executor structurally without importing parent reducer.
type CypherExecutor = contractwrite.Executor

// ProvenanceInstanceRow is one WorkloadInstance node + INSTANCE_OF edge payload
// materialized when provenance resolves uniquely to one Workload in a known
// environment.
type ProvenanceInstanceRow struct {
	InstanceID     string
	WorkloadID     string
	WorkloadName   string
	WorkloadKind   string
	Classification string
	Environment    string
	RepoID         string
	Provenance     string
}

// ProvenanceInstanceWriter persists and retracts provenance-materialized
// WorkloadInstance nodes and their INSTANCE_OF edges.
type ProvenanceInstanceWriter interface {
	WriteWorkloadInstances(ctx context.Context, rows []ProvenanceInstanceRow, scopeID, generationID, evidenceSource string) error
	RetractWorkloadInstances(ctx context.Context, scopeIDs, candidateInstanceIDs []string, generationID, evidenceSource string) error
}

// ProvenanceInstanceRetractCandidateLookup queries candidate WorkloadInstance
// IDs anchored on WorkloadInstance.evidence_source (backed by the
// workload_instance_evidence_source index) and linked to a scope's USES edges
// before edge retraction runs, so both lookup and node retraction stay indexed
// instead of scanning labels.
type ProvenanceInstanceRetractCandidateLookup interface {
	FindRetractCandidateInstanceIDs(ctx context.Context, scopeIDs []string, usesEvidenceSource, instanceEvidenceSource string) ([]string, error)
}

// CypherProvenanceInstanceWriter writes provenance-materialized WorkloadInstance
// nodes (with ON CREATE SET to avoid overwriting repository-materialized nodes)
// and INSTANCE_OF edges, and retracts orphaned provenance instances safely via
// indexed WorkloadInstance.id lookups without disturbing shared-scope instances.
type CypherProvenanceInstanceWriter struct {
	Executor  CypherExecutor
	Graph     GraphQueryRunner
	BatchSize int
}

const provenanceInstanceNodeUpsertCypher = `UNWIND $rows AS row
MERGE (i:WorkloadInstance {id: row.instance_id})
ON CREATE SET i.type = 'workload_instance',
    i.name = row.workload_name,
    i.kind = row.workload_kind,
    i.classification = row.classification,
    i.environment = row.environment,
    i.workload_id = row.workload_id,
    i.repo_id = row.repo_id,
    i.materialization_confidence = row.materialization_confidence,
    i.materialization_provenance = row.materialization_provenance,
    i.evidence_source = row.evidence_source,
    i.scope_id = row.scope_id,
    i.generation_id = row.generation_id,
    i.provenance_scope_ids = [row.scope_id]
WITH i, row
WHERE i.evidence_source = row.evidence_source
SET i.provenance_scope_ids = CASE
    WHEN row.scope_id IN coalesce(i.provenance_scope_ids,
        CASE WHEN i.scope_id IS NOT NULL AND i.scope_id <> '' THEN [i.scope_id] ELSE [] END)
    THEN coalesce(i.provenance_scope_ids,
        CASE WHEN i.scope_id IS NOT NULL AND i.scope_id <> '' THEN [i.scope_id] ELSE [] END)
    ELSE coalesce(i.provenance_scope_ids,
        CASE WHEN i.scope_id IS NOT NULL AND i.scope_id <> '' THEN [i.scope_id] ELSE [] END) + [row.scope_id]
END`

const provenanceInstanceOfEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (i:WorkloadInstance {id: row.instance_id})
WHERE i.evidence_source = row.evidence_source
MATCH (w:Workload {id: row.workload_id})
MERGE (i)-[rel:INSTANCE_OF]->(w)
SET rel.confidence = row.materialization_confidence,
    rel.reason = 'Workload instance resolved from cloud workload provenance',
    rel.evidence_source = row.evidence_source,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id`

const findProvenanceRetractCandidateIDsCypher = `MATCH (i:WorkloadInstance {evidence_source: $instance_evidence_source})
WHERE EXISTS {
  MATCH (i)-[r:USES]->(:CloudResource)
  WHERE r.scope_id IN $scope_ids
    AND r.evidence_source = $uses_evidence_source
}
RETURN DISTINCT i.id AS res_instance_id`

// retractProvenanceWorkloadInstancesCypher anchors on the unique
// WorkloadInstance(id) index, drops only the retracting scopes from
// i.provenance_scope_ids, and DETACH-deletes the node only when no provenance
// scopes AND no USES, RUNS_ON, or DEPLOYMENT_SOURCE edges remain.
const retractProvenanceWorkloadInstancesCypher = `UNWIND $instance_ids AS instance_id
MATCH (i:WorkloadInstance {id: instance_id})
WHERE i.evidence_source = $evidence_source
SET i.provenance_scope_ids = [s IN coalesce(i.provenance_scope_ids,
    CASE WHEN i.scope_id IS NOT NULL AND i.scope_id <> '' THEN [i.scope_id] ELSE [] END)
    WHERE NOT (s IN $scope_ids)]
WITH i
WHERE size(coalesce(i.provenance_scope_ids, [])) = 0
  AND NOT (i)-[:USES|RUNS_ON|DEPLOYMENT_SOURCE]-()
DETACH DELETE i`

// WriteWorkloadInstances persists WorkloadInstance nodes and INSTANCE_OF edges
// deterministically in bounded UNWIND batches.
func (w CypherProvenanceInstanceWriter) WriteWorkloadInstances(
	ctx context.Context,
	rows []ProvenanceInstanceRow,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.Executor == nil {
		return fmt.Errorf("provenance workload instance writer executor is required")
	}
	deduped := make([]ProvenanceInstanceRow, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(row.InstanceID)
		if id == "" || strings.TrimSpace(row.WorkloadID) == "" || strings.TrimSpace(row.Environment) == "" {
			return fmt.Errorf("provenance workload instance row requires non-empty instance_id, workload_id, and environment")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, row)
	}
	sort.Slice(deduped, func(i, j int) bool {
		return deduped[i].InstanceID < deduped[j].InstanceID
	})

	payloadRows := make([]map[string]any, 0, len(deduped))
	for _, row := range deduped {
		name := row.WorkloadName
		if name == "" {
			name = row.WorkloadID
		}
		kind := row.WorkloadKind
		if kind == "" {
			kind = "service"
		}
		classification := row.Classification
		if classification == "" {
			classification = "runtime"
		}
		provenance := row.Provenance
		if provenance == "" {
			provenance = string(ProvenanceSourceImageBuiltFrom)
		}
		payloadRows = append(payloadRows, map[string]any{
			"instance_id":                row.InstanceID,
			"workload_id":                row.WorkloadID,
			"workload_name":              name,
			"workload_kind":              kind,
			"classification":             classification,
			"environment":                row.Environment,
			"repo_id":                    row.RepoID,
			"materialization_confidence": provenanceMaterializationConfidence,
			"materialization_provenance": provenance,
			"evidence_source":            evidenceSource,
			"scope_id":                   scopeID,
			"generation_id":              generationID,
		})
	}

	batchSize := w.BatchSize
	if batchSize <= 0 {
		batchSize = defaultProvenanceBatchSize
	}
	for start := 0; start < len(payloadRows); start += batchSize {
		end := min(start+batchSize, len(payloadRows))
		batch := payloadRows[start:end]
		if err := w.Executor.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalUpsert, Cypher: provenanceInstanceNodeUpsertCypher, Parameters: map[string]any{"rows": batch}}); err != nil {
			return fmt.Errorf("write provenance workload instances: %w", err)
		}
		if err := w.Executor.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalUpsert, Cypher: provenanceInstanceOfEdgeUpsertCypher, Parameters: map[string]any{"rows": batch}}); err != nil {
			return fmt.Errorf("write provenance INSTANCE_OF edges: %w", err)
		}
	}
	return nil
}

// FindRetractCandidateInstanceIDs queries WorkloadInstance.id values anchored on
// workload_instance_evidence_source and linked to scopeIDs via USES edges
// before USES retraction removes them.
func (w CypherProvenanceInstanceWriter) FindRetractCandidateInstanceIDs(
	ctx context.Context,
	scopeIDs []string,
	usesEvidenceSource string,
	instanceEvidenceSource string,
) ([]string, error) {
	if len(scopeIDs) == 0 || w.Graph == nil {
		return nil, nil
	}
	if strings.TrimSpace(usesEvidenceSource) == "" || strings.TrimSpace(instanceEvidenceSource) == "" {
		return nil, fmt.Errorf("provenance workload instance candidate lookup requires evidence sources")
	}
	rows, err := w.Graph.Run(ctx, findProvenanceRetractCandidateIDsCypher, map[string]any{
		"scope_ids":                scopeIDs,
		"uses_evidence_source":     usesEvidenceSource,
		"instance_evidence_source": instanceEvidenceSource,
	})
	if err != nil {
		return nil, fmt.Errorf("find provenance workload instance retract candidates: %w", err)
	}
	return normalizeInstanceIDsFromRows(rows), nil
}

// RetractWorkloadInstances drops retracting scopes from provenance_scope_ids and
// DETACH-deletes candidate WorkloadInstance nodes only when no provenance
// scopes and no runtime USES/RUNS_ON/DEPLOYMENT_SOURCE edges remain.
func (w CypherProvenanceInstanceWriter) RetractWorkloadInstances(
	ctx context.Context,
	scopeIDs []string,
	candidateInstanceIDs []string,
	_ string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.Executor == nil {
		return fmt.Errorf("provenance workload instance writer executor is required")
	}
	if strings.TrimSpace(evidenceSource) == "" {
		return fmt.Errorf("provenance workload instance retract requires evidence_source")
	}
	ids := dedupSortedStrings(candidateInstanceIDs)
	if len(ids) == 0 {
		return nil
	}
	batchSize := w.BatchSize
	if batchSize <= 0 {
		batchSize = defaultProvenanceBatchSize
	}
	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		if err := w.Executor.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalRetract, Cypher: retractProvenanceWorkloadInstancesCypher, Parameters: map[string]any{
			"scope_ids":       scopeIDs,
			"instance_ids":    ids[start:end],
			"evidence_source": evidenceSource,
		}}); err != nil {
			return fmt.Errorf("retract provenance workload instances: %w", err)
		}
	}
	return nil
}

func normalizeInstanceIDsFromRows(rows []map[string]any) []string {
	if len(rows) == 0 {
		return nil
	}
	raw := make([]string, 0, len(rows))
	for _, row := range rows {
		if id, _ := row["res_instance_id"].(string); strings.TrimSpace(id) != "" {
			raw = append(raw, strings.TrimSpace(id))
		}
	}
	return dedupSortedStrings(raw)
}

func dedupSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
