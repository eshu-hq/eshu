// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// DefaultMaterializerBatchSize is the default batch size for UNWIND operations.
const DefaultMaterializerBatchSize = 500

// MaterializeResult holds counts from one materialization pass.
type MaterializeResult struct {
	WorkloadsWritten            int
	InstancesWritten            int
	DeploymentSourcesWritten    int
	RuntimePlatformsWritten     int
	EndpointsWritten            int
	SameNameEdgesWritten        int
	RepoDependenciesWritten     int
	WorkloadDependenciesWritten int
	WorkloadWriteDuration       time.Duration
	InstanceWriteDuration       time.Duration
	DeploymentSourceDuration    time.Duration
	RuntimePlatformDuration     time.Duration
	EndpointWriteDuration       time.Duration
}

// WorkloadMaterializer converts projection results into canonical graph
// writes. It is the Go equivalent of Python's materialize_workloads orchestrator.
type WorkloadMaterializer struct {
	executor  contractwrite.Executor
	BatchSize int
	// DeploymentSourceProber optionally guards the deployment-source batch
	// against absent write targets (#6184); nil keeps the legacy write.
	// Logger and Instruments are nil-safe.
	DeploymentSourceProber GraphExistenceProber
	// SiblingLookup optionally finds same-named Workload nodes in other
	// repositories so Materialize can write SAME_NAME correlation edges
	// (#5385 section 1.3); nil keeps the legacy no-edge write.
	SiblingLookup WorkloadSiblingLookup
	Logger        *slog.Logger
	Instruments   *telemetry.Instruments
}

// NewWorkloadMaterializer returns a WorkloadMaterializer backed by the given
// CypherExecutor.
func NewWorkloadMaterializer(executor contractwrite.Executor) *WorkloadMaterializer {
	return &WorkloadMaterializer{executor: executor}
}

// CypherExecutor returns the underlying reducer Cypher executor.
func (m *WorkloadMaterializer) CypherExecutor() contractwrite.Executor {
	if m == nil {
		return nil
	}

	return m.executor
}

// batchSize returns the configured batch size or DefaultMaterializerBatchSize if zero.
func (m *WorkloadMaterializer) batchSize() int {
	if m.BatchSize <= 0 {
		return DefaultMaterializerBatchSize
	}
	return m.BatchSize
}

// executeBatched splits rows into chunks and executes the given Cypher query with UNWIND.
func (m *WorkloadMaterializer) executeBatched(ctx context.Context, cypher string, rows []map[string]any) error {
	return m.executeBatchedWithParams(ctx, cypher, rows, nil)
}

// executeBatchedWithParams splits rows into chunks and executes the given Cypher
// query with UNWIND, merging extra statement-scoped scalar parameters (such as a
// materialization edge-confidence weight) into every chunk execution alongside
// $rows. The extra parameters are constant for the whole batch, so the planner
// treats them as fixed rather than as per-row data.
func (m *WorkloadMaterializer) executeBatchedWithParams(
	ctx context.Context,
	cypher string,
	rows []map[string]any,
	extra map[string]any,
) error {
	batchSize := m.batchSize()
	for i := 0; i < len(rows); i += batchSize {
		end := i + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[i:end]
		params := map[string]any{"rows": chunk}
		for k, v := range extra {
			params[k] = v
		}
		if err := m.executor.Execute(ctx, contractwrite.Statement{Operation: contractwrite.OperationCanonicalUpsert, Cypher: cypher, Parameters: params}); err != nil {
			return err
		}
	}
	return nil
}

// Materialize writes all canonical workload, instance, deployment source, and
// runtime platform nodes and edges from a ProjectionResult.
func (m *WorkloadMaterializer) Materialize(
	ctx context.Context,
	projection *ProjectionResult,
) (MaterializeResult, error) {
	total := len(projection.WorkloadRows) +
		len(projection.InstanceRows) +
		len(projection.DeploymentSourceRows) +
		len(projection.RuntimePlatformRows) +
		len(projection.EndpointRows)

	if total == 0 {
		return MaterializeResult{}, nil
	}
	if m.executor == nil {
		return MaterializeResult{}, fmt.Errorf("workload materializer executor is required")
	}

	var result MaterializeResult

	// Batch workloads
	if len(projection.WorkloadRows) > 0 {
		stageStarted := time.Now()
		rows := make([]map[string]any, len(projection.WorkloadRows))
		for i, row := range projection.WorkloadRows {
			rows[i] = map[string]any{
				"repo_id":                    row.RepoID,
				"workload_id":                row.WorkloadID,
				"workload_name":              row.WorkloadName,
				"workload_kind":              row.WorkloadKind,
				"classification":             row.Classification,
				"materialization_confidence": row.Confidence,
				"materialization_provenance": row.Provenance,
				"evidence_source":            EvidenceSourceWorkloads,
				"scope_id":                   projection.ScopeID,
				"generation_id":              projection.GenerationID,
			}
		}
		m.countIdentityCollisions(ctx, rows, "workload_id")
		nodeRows := dedupeMaterializerRowsByString(rows, "workload_id")
		if err := m.executeBatched(ctx, batchWorkloadNodeUpsertCypher, nodeRows); err != nil {
			return result, fmt.Errorf("write workloads: %w", err)
		}
		if err := m.executeBatched(ctx, batchWorkloadDefinesEdgeUpsertCypher, rows); err != nil {
			return result, fmt.Errorf("write workload defines edges: %w", err)
		}
		result.WorkloadWriteDuration = time.Since(stageStarted)
		result.WorkloadsWritten = len(nodeRows)
		sameNameWritten, err := m.writeSameNameEdges(ctx, projection)
		if err != nil {
			return result, fmt.Errorf("write same-name edges: %w", err)
		}
		result.SameNameEdgesWritten = sameNameWritten
	}

	// Batch instances
	if len(projection.InstanceRows) > 0 {
		stageStarted := time.Now()
		rows := make([]map[string]any, len(projection.InstanceRows))
		for i, row := range projection.InstanceRows {
			rows[i] = map[string]any{
				"workload_id":                row.WorkloadID,
				"instance_id":                row.InstanceID,
				"workload_name":              row.WorkloadName,
				"workload_kind":              row.WorkloadKind,
				"classification":             row.Classification,
				"environment":                row.Environment,
				"repo_id":                    row.RepoID,
				"materialization_confidence": row.Confidence,
				"materialization_provenance": row.Provenance,
				"evidence_source":            EvidenceSourceWorkloads,
				"scope_id":                   projection.ScopeID,
				"generation_id":              projection.GenerationID,
			}
		}
		m.countIdentityCollisions(ctx, rows, "instance_id")
		nodeRows := dedupeMaterializerRowsByString(rows, "instance_id")
		if err := m.executeBatched(ctx, batchWorkloadInstanceNodeUpsertCypher, nodeRows); err != nil {
			return result, fmt.Errorf("write instances: %w", err)
		}
		if err := m.executeBatched(ctx, batchWorkloadInstanceOfEdgeUpsertCypher, rows); err != nil {
			return result, fmt.Errorf("write instance edges: %w", err)
		}
		result.InstanceWriteDuration = time.Since(stageStarted)
		result.InstancesWritten = len(nodeRows)
	}

	// Batch deployment sources
	if len(projection.DeploymentSourceRows) > 0 {
		// Fail closed on absent write targets (#6184): a miss defers retryably
		// instead of MERGing against nothing while counting the row written.
		if err := checkDeploymentSourceTargets(ctx, m.DeploymentSourceProber, m.Logger, m.Instruments, projection.DeploymentSourceRows); err != nil {
			return result, fmt.Errorf("write deployment sources: %w", err)
		}
		stageStarted := time.Now()
		rows := make([]map[string]any, len(projection.DeploymentSourceRows))
		for i, row := range projection.DeploymentSourceRows {
			rows[i] = map[string]any{
				"instance_id":           row.InstanceID,
				"deployment_repo_id":    row.DeploymentRepoID,
				"deployment_confidence": row.Confidence,
				"deployment_provenance": row.Provenance,
				"evidence_source":       EvidenceSourceWorkloads,
			}
		}
		if err := m.executeBatched(ctx, batchDeploymentSourceUpsertCypher, rows); err != nil {
			return result, fmt.Errorf("write deployment sources: %w", err)
		}
		result.DeploymentSourceDuration = time.Since(stageStarted)
		result.DeploymentSourcesWritten = len(projection.DeploymentSourceRows)
	}

	// Batch runtime platforms
	if len(projection.RuntimePlatformRows) > 0 {
		if _, ok := m.executor.(contractwrite.GroupExecutor); !ok {
			return result, fmt.Errorf("write runtime platform edges: atomic Cypher group executor is required")
		}
		stageStarted := time.Now()
		rows := make([]map[string]any, len(projection.RuntimePlatformRows))
		for i, row := range projection.RuntimePlatformRows {
			rows[i] = map[string]any{
				"instance_id":         row.InstanceID,
				"platform_id":         row.PlatformID,
				"platform_name":       row.PlatformName,
				"platform_kind":       row.PlatformKind,
				"platform_provider":   row.PlatformProvider,
				"environment":         row.Environment,
				"platform_region":     row.PlatformRegion,
				"platform_locator":    row.PlatformLocator,
				"platform_confidence": runtimePlatformConfidence(row.Confidence),
				"evidence_source":     EvidenceSourceWorkloads,
			}
		}
		nodeRows := dedupeMaterializerRowsByString(rows, "platform_id")
		if err := m.executeBatched(ctx, batchRuntimePlatformNodeUpsertCypher, nodeRows); err != nil {
			return result, fmt.Errorf("write runtime platforms: %w", err)
		}
		if err := m.executeBatchedGroup(ctx, []string{
			contractwrite.BatchRunsOnLegacyCleanupCypher,
			batchRuntimePlatformRunsOnEdgeUpsertCypher,
			batchRuntimePlatformRunsOnOwnedEdgePropertiesCypher,
		}, rows); err != nil {
			return result, fmt.Errorf("write atomic runtime platform edges: %w", err)
		}
		result.RuntimePlatformDuration = time.Since(stageStarted)
		result.RuntimePlatformsWritten = len(nodeRows)
	}

	// Batch API endpoints.
	if len(projection.EndpointRows) > 0 {
		stageStarted := time.Now()
		rows := make([]map[string]any, len(projection.EndpointRows))
		for i, row := range projection.EndpointRows {
			rows[i] = map[string]any{
				"endpoint_id":     row.EndpointID,
				"repo_id":         row.RepoID,
				"workload_id":     row.WorkloadID,
				"workload_name":   row.WorkloadName,
				"path":            row.Path,
				"methods":         row.Methods,
				"operation_ids":   row.OperationIDs,
				"source_kinds":    row.SourceKinds,
				"source_paths":    row.SourcePaths,
				"spec_versions":   row.SpecVersions,
				"api_versions":    row.APIVersions,
				"evidence_source": EvidenceSourceWorkloads,
				"scope_id":        projection.ScopeID,
				"generation_id":   projection.GenerationID,
			}
		}
		nodeRows := dedupeMaterializerRowsByString(rows, "endpoint_id")
		if err := m.executeBatched(ctx, batchAPIEndpointNodeUpsertCypher, nodeRows); err != nil {
			return result, fmt.Errorf("write api endpoints: %w", err)
		}
		if err := m.executeBatched(ctx, batchAPIEndpointRepoEdgeUpsertCypher, rows); err != nil {
			return result, fmt.Errorf("write api endpoint repository edges: %w", err)
		}
		if err := m.executeBatched(ctx, batchAPIEndpointWorkloadEdgeUpsertCypher, rows); err != nil {
			return result, fmt.Errorf("write api endpoint workload edges: %w", err)
		}
		result.EndpointWriteDuration = time.Since(stageStarted)
		result.EndpointsWritten = len(nodeRows)
	}

	return result, nil
}

// MaterializeDependencies writes repo and workload DEPENDS_ON edges.
func (m *WorkloadMaterializer) MaterializeDependencies(
	ctx context.Context,
	repoDeps []RepoDependencyRow,
	workloadDeps []WorkloadDependencyRow,
) (MaterializeResult, error) {
	total := len(repoDeps) + len(workloadDeps)
	if total == 0 {
		return MaterializeResult{}, nil
	}
	if m.executor == nil {
		return MaterializeResult{}, fmt.Errorf("workload materializer executor is required")
	}

	var result MaterializeResult

	// Batch repo dependencies
	if len(repoDeps) > 0 {
		rows := make([]map[string]any, len(repoDeps))
		for i, row := range repoDeps {
			rows[i] = map[string]any{
				"repo_id":         row.RepoID,
				"target_repo_id":  row.TargetRepoID,
				"reason":          repoDependencyReason(row.Reason),
				"evidence_source": EvidenceSourceWorkloads,
			}
		}
		if err := m.executeBatchedWithParams(ctx, batchRepoDependencyUpsertCypher, rows, map[string]any{
			cloud.MaterializationConfidenceParam: cloud.RuntimeServiceDependencyEdgeConfidence,
		}); err != nil {
			return result, fmt.Errorf("write repo dependencies: %w", err)
		}
		result.RepoDependenciesWritten = len(repoDeps)
	}

	// Batch workload dependencies
	if len(workloadDeps) > 0 {
		rows := make([]map[string]any, len(workloadDeps))
		for i, row := range workloadDeps {
			rows[i] = map[string]any{
				"workload_id":        row.WorkloadID,
				"target_workload_id": row.TargetWorkloadID,
				"evidence_source":    EvidenceSourceWorkloads,
			}
		}
		if err := m.executeBatchedWithParams(ctx, batchWorkloadDependencyUpsertCypher, rows, map[string]any{
			cloud.MaterializationConfidenceParam: cloud.RuntimeServiceDependencyEdgeConfidence,
		}); err != nil {
			return result, fmt.Errorf("write workload dependencies: %w", err)
		}
		result.WorkloadDependenciesWritten = len(workloadDeps)
	}

	return result, nil
}

const defaultRepoDependencyReason = "Repository depends on target repository"

func repoDependencyReason(reason string) string {
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		return trimmed
	}
	return defaultRepoDependencyReason
}

func runtimePlatformConfidence(confidence float64) float64 {
	if confidence <= 0 {
		return cloud.DefaultRuntimePlatformEdgeConfidence
	}
	return confidence
}

func dedupeMaterializerRowsByString(rows []map[string]any, key string) []map[string]any {
	if len(rows) < 2 {
		return rows
	}
	seen := make(map[string]struct{}, len(rows))
	deduped := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		value, _ := row[key].(string)
		if value == "" {
			deduped = append(deduped, row)
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		deduped = append(deduped, row)
	}
	return deduped
}

func (m *WorkloadMaterializer) executeBatchedGroup(
	ctx context.Context,
	queries []string,
	rows []map[string]any,
) error {
	executor, ok := m.executor.(contractwrite.GroupExecutor)
	if !ok {
		return fmt.Errorf("atomic Cypher group executor is required")
	}
	batchSize := m.batchSize()
	for start := 0; start < len(rows); start += batchSize {
		end := start + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		params := map[string]any{"rows": rows[start:end]}
		statements := make([]contractwrite.Statement, 0, len(queries))
		for _, query := range queries {
			statements = append(statements, contractwrite.Statement{
				Operation:  contractwrite.OperationCanonicalUpsert,
				Cypher:     query,
				Parameters: params,
			})
		}
		if err := executor.ExecuteGroup(ctx, statements); err != nil {
			return err
		}
	}
	return nil
}
