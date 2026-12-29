// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
)

// commitEdges retracts this scope's USES edges and provenance-owned
// WorkloadInstance nodes, writes provenance WorkloadInstance nodes before USES
// edges, and rewrites every resolved USES row. The retract is skipped only for
// the first commit of a scope's first generation; recommit forces it.
func (h WorkloadCloudRelationshipMaterializationHandler) commitEdges(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []map[string]any,
	provenanceInstances []workloadinstance.ProvenanceInstanceRow,
	recommit bool,
) error {
	skipRetract := false
	if !recommit {
		var err error
		if skipRetract, err = h.shouldSkipRetract(ctx, intent); err != nil {
			return err
		}
	}
	if !skipRetract {
		var candidateInstanceIDs []string
		if h.ProvenanceInstanceWriter != nil {
			if finder, ok := h.ProvenanceInstanceWriter.(workloadinstance.ProvenanceInstanceRetractCandidateLookup); ok {
				var findErr error
				candidateInstanceIDs, findErr = finder.FindRetractCandidateInstanceIDs(
					ctx,
					[]string{intent.ScopeID},
					workloadCloudRelationshipEvidenceSource,
					workloadinstance.ProvenanceEvidenceSource,
				)
				if findErr != nil {
					return fmt.Errorf("find provenance workload instances for retract: %w", findErr)
				}
				candidateInstanceIDs = subtractProvenanceInstanceIDs(candidateInstanceIDs, provenanceInstances)
			}
		}
		if err := h.EdgeWriter.RetractWorkloadCloudRelationshipEdges(
			ctx,
			[]string{intent.ScopeID},
			intent.GenerationID,
			workloadCloudRelationshipEvidenceSource,
		); err != nil {
			return fmt.Errorf("retract workload cloud USES edges: %w", err)
		}
		if h.ProvenanceInstanceWriter != nil {
			if err := h.ProvenanceInstanceWriter.RetractWorkloadInstances(
				ctx,
				[]string{intent.ScopeID},
				candidateInstanceIDs,
				intent.GenerationID,
				workloadinstance.ProvenanceEvidenceSource,
			); err != nil {
				return fmt.Errorf("retract provenance workload instances: %w", err)
			}
		}
	}
	if h.ProvenanceInstanceWriter != nil && len(provenanceInstances) > 0 {
		if err := h.ProvenanceInstanceWriter.WriteWorkloadInstances(
			ctx,
			provenanceInstances,
			intent.ScopeID,
			intent.GenerationID,
			workloadinstance.ProvenanceEvidenceSource,
		); err != nil {
			return fmt.Errorf("write provenance workload instances: %w", err)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if err := h.EdgeWriter.WriteWorkloadCloudRelationshipEdges(
		ctx,
		rows,
		intent.ScopeID,
		intent.GenerationID,
		workloadCloudRelationshipEvidenceSource,
	); err != nil {
		return fmt.Errorf("write workload cloud USES edges: %w", err)
	}
	return nil
}

func subtractProvenanceInstanceIDs(candidates []string, keep []workloadinstance.ProvenanceInstanceRow) []string {
	if len(candidates) == 0 || len(keep) == 0 {
		return candidates
	}
	keepSet := make(map[string]struct{}, len(keep))
	for _, row := range keep {
		if row.InstanceID != "" {
			keepSet[row.InstanceID] = struct{}{}
		}
	}
	out := make([]string, 0, len(candidates))
	for _, id := range candidates {
		if _, ok := keepSet[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

func (h WorkloadCloudRelationshipMaterializationHandler) shouldSkipRetract(ctx context.Context, intent reducercontract.Intent) (bool, error) {
	if h.PriorGenerationCheck == nil || intent.AttemptCount > 1 {
		return false, nil
	}
	hasPrior, err := h.PriorGenerationCheck(ctx, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return false, fmt.Errorf("check prior generation for workload cloud relationship retract: %w", err)
	}
	return !hasPrior, nil
}
