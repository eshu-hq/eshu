// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/retract"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// workloadMaterializationSubDurations converts the internal per-phase timing
// struct into the Result.SubDurations map so the service layer can emit
// per-phase log attributes alongside handler_duration_seconds. Keys use the
// same names as the workload materialization log attributes without the
// "_duration_seconds" suffix so callers can reconstruct attribute names
// consistently.
func workloadMaterializationSubDurations(t workloadMaterializationTiming) map[string]float64 {
	return map[string]float64{
		"load_inputs":      t.loadInputsDuration.Seconds(),
		"build_projection": t.buildProjectionDuration.Seconds(),
		"graph_write":      t.graphWriteDuration.Seconds(),
		"instance_retract": t.instanceRetract.Seconds(),
		"dep_reconcile":    t.dependencyReconcile.Seconds(),
		"dep_retract":      t.dependencyRetract.Seconds(),
		"dep_write":        t.dependencyWrite.Seconds(),
		"phase_publish":    t.phasePublishDuration.Seconds(),
	}
}

// logWorkloadMaterializationCompleted emits the single structured completion
// log for one workload materialization pass, carrying row counts and
// per-phase durations (including the #5473 superseded-instance retraction
// count/duration) so an operator can attribute slow or unexpectedly large
// passes to a specific phase from logs alone.
func logWorkloadMaterializationCompleted(
	ctx context.Context,
	intent reducercontract.Intent,
	candidates []workload.WorkloadCandidate,
	selection workload.CandidateSelectionReport,
	projection *workload.ProjectionResult,
	materializeResult workload.MaterializeResult,
	timing workloadMaterializationTiming,
	instanceRetractRows int,
	dependencyRetractRows int,
	dependencyWriteRows int,
) {
	workloadRows := 0
	instanceRows := 0
	deploymentSourceRows := 0
	runtimePlatformRows := 0
	endpointRows := 0
	if projection != nil {
		workloadRows = len(projection.WorkloadRows)
		instanceRows = len(projection.InstanceRows)
		deploymentSourceRows = len(projection.DeploymentSourceRows)
		runtimePlatformRows = len(projection.RuntimePlatformRows)
		endpointRows = len(projection.EndpointRows)
	}

	slog.InfoContext(
		ctx, "workload materialization completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainWorkloadMaterialization)),
		slog.String("intent_id", intent.IntentID),
		slog.Any("entity_keys", intent.EntityKeys),
		slog.Int("candidate_count", len(candidates)),
		slog.Int("scope_candidate_count", selection.Admitted),
		slog.Int("selected_candidate_count", selection.Selected),
		slog.String("selection_reason", string(selection.Reason)),
		slog.Int("workload_row_count", workloadRows),
		slog.Int("instance_row_count", instanceRows),
		slog.Int("deployment_source_row_count", deploymentSourceRows),
		slog.Int("runtime_platform_row_count", runtimePlatformRows),
		slog.Int("endpoint_row_count", endpointRows),
		slog.Int("workloads_written", materializeResult.WorkloadsWritten),
		slog.Int("instances_written", materializeResult.InstancesWritten),
		slog.Int("deployment_sources_written", materializeResult.DeploymentSourcesWritten),
		slog.Int("runtime_platforms_written", materializeResult.RuntimePlatformsWritten),
		slog.Int("endpoints_written", materializeResult.EndpointsWritten),
		slog.Int("instance_retract_row_count", instanceRetractRows),
		slog.Int("dependency_retract_row_count", dependencyRetractRows),
		slog.Int("dependency_write_row_count", dependencyWriteRows),
		slog.Float64("load_inputs_duration_seconds", timing.loadInputsDuration.Seconds()),
		slog.Float64("build_projection_duration_seconds", timing.buildProjectionDuration.Seconds()),
		slog.Float64("graph_write_duration_seconds", timing.graphWriteDuration.Seconds()),
		slog.Float64("instance_retract_duration_seconds", timing.instanceRetract.Seconds()),
		slog.Float64("workload_graph_write_duration_seconds", materializeResult.WorkloadWriteDuration.Seconds()),
		slog.Float64("instance_graph_write_duration_seconds", materializeResult.InstanceWriteDuration.Seconds()),
		slog.Float64("deployment_source_graph_write_duration_seconds", materializeResult.DeploymentSourceDuration.Seconds()),
		slog.Float64("runtime_platform_graph_write_duration_seconds", materializeResult.RuntimePlatformDuration.Seconds()),
		slog.Float64("endpoint_graph_write_duration_seconds", materializeResult.EndpointWriteDuration.Seconds()),
		slog.Float64("dependency_reconcile_duration_seconds", timing.dependencyReconcile.Seconds()),
		slog.Float64("dependency_retract_duration_seconds", timing.dependencyRetract.Seconds()),
		slog.Float64("dependency_write_duration_seconds", timing.dependencyWrite.Seconds()),
		slog.Float64("phase_publish_duration_seconds", timing.phasePublishDuration.Seconds()),
		slog.Float64("total_duration_seconds", timing.totalDuration.Seconds()),
	)
}

func retractStaleRepoReadinessPresence(
	ctx context.Context,
	presenceWriter readiness.EndpointPresenceWriter,
	scopeID, generationID string,
	repoIDs []string,
) error {
	if presenceWriter == nil {
		return nil
	}
	for _, keyspace := range repoReadinessPresenceKeyspaces {
		if err := presenceWriter.RetractStaleRepoGenerations(ctx, keyspace, scopeID, generationID, repoIDs); err != nil {
			return fmt.Errorf("retract stale %s presence before repo readiness: %w", keyspace, err)
		}
	}
	return nil
}

// recordWorkloadMaterializationReopenFingerprint stores the narrowed read's
// input fingerprint on a run that is about to succeed, fenced on its exact
// claim (#10877 parity with the deployable-unit #8283 path). A nil recorder,
// an unfingerprinted read, or an unclaimed run records nothing.
func (h WorkloadMaterializationHandler) recordWorkloadMaterializationReopenFingerprint(
	ctx context.Context,
	intent reducercontract.Intent,
	inputs workload.WorkloadProjectionInputs,
) error {
	if h.ReopenFingerprintRecorder == nil || !inputs.ResolvedFingerprinted || intent.ClaimedAt == nil {
		return nil
	}
	if err := h.ReopenFingerprintRecorder.RecordWorkloadMaterializationReopenFingerprint(
		ctx, intent.IntentID, intent.ClaimedAt.UTC(), inputs.ResolvedFingerprint,
	); err != nil {
		return fmt.Errorf("record workload materialization reopen fingerprint: %w", err)
	}
	return nil
}

// scopeKeepLists projects the scope's admitted candidates through the same
// builder the write path uses and keys the workload and endpoint ids by
// repository. Those ids depend only on the candidate, so the write path's
// infrastructure-platform read is not needed here.
func scopeKeepLists(repoIDs []string, keep repositoryEdgeKeepSource) []retract.KeepList {
	workloadIDs, endpointIDs := map[string][]string{}, map[string][]string{}
	if len(keep.candidates) > 0 {
		// Nil tally: the keep-list rebuilds the write path's rows read-only;
		// the handler's own build counts the drops.
		projection := workload.BuildProjectionRowsWithInfrastructurePlatforms(keep.candidates, keep.environments, nil, nil)
		for _, row := range projection.WorkloadRows {
			workloadIDs[row.RepoID] = append(workloadIDs[row.RepoID], row.WorkloadID)
		}
		for _, row := range projection.EndpointRows {
			endpointIDs[row.RepoID] = append(endpointIDs[row.RepoID], row.EndpointID)
		}
	}
	return retract.KeepLists(repoIDs, workloadIDs, endpointIDs)
}

// loadInfrastructurePlatforms reads the platforms already provisioned by the
// candidates' infrastructure repositories; a nil lookup loads none.
func (h WorkloadMaterializationHandler) loadInfrastructurePlatforms(
	ctx context.Context,
	candidates []workload.WorkloadCandidate,
) (map[string][]cloud.InfrastructurePlatformRow, error) {
	if h.InfrastructurePlatformLookup == nil {
		return nil, nil
	}
	repoIDs := uniqueProvisioningRepoIDs(candidates)
	if len(repoIDs) == 0 {
		return nil, nil
	}
	platforms, err := h.InfrastructurePlatformLookup.ListProvisionedPlatforms(ctx, repoIDs)
	if err != nil {
		return nil, fmt.Errorf("load provisioned infrastructure platforms: %w", err)
	}
	return platforms, nil
}

func uniqueProvisioningRepoIDs(candidates []workload.WorkloadCandidate) []string {
	seen := make(map[string]struct{})
	var repoIDs []string
	for _, candidate := range candidates {
		for _, repoID := range candidate.ProvisioningRepoIDs {
			if repoID == "" {
				continue
			}
			if _, ok := seen[repoID]; ok {
				continue
			}
			seen[repoID] = struct{}{}
			repoIDs = append(repoIDs, repoID)
		}
	}
	return repoIDs
}
