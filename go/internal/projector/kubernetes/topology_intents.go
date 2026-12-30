// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"strings"

	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// BuildTopologyMaterializationReducerIntent builds one
// kubernetes_topology_materialization intent per scope generation that
// observed any live Kubernetes object or is a complete cluster snapshot. The
// topology edges anchor on the KubernetesWorkload nodes that
// kubernetes_workload_materialization commits, so the intent uses that
// domain's trigger and carries its acceptance unit as the entity key; the
// claim gate then holds it until those nodes (or the empty-generation phase)
// commit. A complete cluster snapshot adds cluster_id and reconcile_complete=true
// so the handler can retract cluster-wide (including emptied clusters); a
// partial cluster snapshot adds only cluster_id so the handler can run
// warning-gated per-label absent-node retraction while keeping edge retraction
// and ownership pruning observed-only.
func BuildTopologyMaterializationReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	intent, ok := buildLiveObjectReducerIntent(
		scopeValue, generation, lookup,
		reducer.DomainKubernetesTopologyMaterialization,
		workloadMaterializationAcceptanceUnit(scopeValue.ScopeID),
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	intent.Payload = reconcileSnapshotPayload(scopeValue, generation)
	return intent, true
}

// reconcileSnapshotPayload returns the snapshot metadata payload for a
// kubernetes_live cluster scope with a known cluster_id, or nil for any other
// scope. Complete snapshots carry both cluster_id and reconcile_complete=true;
// partial snapshots carry only cluster_id so cluster-wide edge retraction and
// ownership pruning remain strictly gated on reconcile_complete=true.
func reconcileSnapshotPayload(scopeValue scope.IngestionScope, generation scope.ScopeGeneration) map[string]any {
	clusterID := strings.TrimSpace(scopeValue.Metadata["cluster_id"])
	if scopeValue.ScopeKind != scope.KindCluster ||
		scopeValue.CollectorKind != scope.CollectorKubernetesLive ||
		clusterID == "" {
		return nil
	}
	payload := map[string]any{
		"cluster_id": clusterID,
	}
	if isCompleteFreshnessHint(generation.FreshnessHint) {
		payload["reconcile_complete"] = true
	}
	return payload
}

// isCompleteClusterSnapshot reports whether scopeValue and generation describe
// a complete kubernetes_live cluster snapshot with a known cluster_id.
func isCompleteClusterSnapshot(scopeValue scope.IngestionScope, generation scope.ScopeGeneration) bool {
	payload := reconcileSnapshotPayload(scopeValue, generation)
	complete, _ := payload["reconcile_complete"].(bool)
	return complete
}
