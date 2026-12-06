// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// CypherExecutor executes parameterized Cypher write statements. Matches
// reducer.CypherExecutor structurally without importing parent reducer.
type CypherExecutor interface {
	ExecuteCypher(ctx context.Context, cypher string, params map[string]any) error
}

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
	RetractWorkloadInstances(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

// CypherProvenanceInstanceWriter writes provenance-materialized WorkloadInstance
// nodes (with ON CREATE SET to avoid overwriting repository-materialized nodes)
// and INSTANCE_OF edges, and retracts only instances created by its own
// scope_id and evidence_source.
type CypherProvenanceInstanceWriter struct {
	Executor  CypherExecutor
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
    i.generation_id = row.generation_id`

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

const retractProvenanceWorkloadInstancesCypher = `MATCH (i:WorkloadInstance)
WHERE i.scope_id IN $scope_ids
  AND i.evidence_source = $evidence_source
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
		if err := w.Executor.ExecuteCypher(ctx, provenanceInstanceNodeUpsertCypher, map[string]any{"rows": batch}); err != nil {
			return fmt.Errorf("write provenance workload instances: %w", err)
		}
		if err := w.Executor.ExecuteCypher(ctx, provenanceInstanceOfEdgeUpsertCypher, map[string]any{"rows": batch}); err != nil {
			return fmt.Errorf("write provenance INSTANCE_OF edges: %w", err)
		}
	}
	return nil
}

// RetractWorkloadInstances deletes WorkloadInstance nodes (and incident edges)
// created by the named scope(s) and evidenceSource via auto-commit ExecuteCypher.
func (w CypherProvenanceInstanceWriter) RetractWorkloadInstances(
	ctx context.Context,
	scopeIDs []string,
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
	if err := w.Executor.ExecuteCypher(ctx, retractProvenanceWorkloadInstancesCypher, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	}); err != nil {
		return fmt.Errorf("retract provenance workload instances: %w", err)
	}
	return nil
}
