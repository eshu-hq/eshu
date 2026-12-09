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
// commit. A complete cluster snapshot adds the reconcile_complete payload the
// handler needs before it retracts cluster-wide, so a cluster that emptied
// still retracts its edges; any other generation retracts only by observed
// source.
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

// reconcileSnapshotPayload returns the reconcile_complete payload for a
// complete kubernetes_live cluster snapshot with a known cluster_id, or nil
// for any other generation. Reducer handlers retract cluster-wide only when
// this payload is present.
func reconcileSnapshotPayload(scopeValue scope.IngestionScope, generation scope.ScopeGeneration) map[string]any {
	clusterID := strings.TrimSpace(scopeValue.Metadata["cluster_id"])
	if scopeValue.ScopeKind != scope.KindCluster ||
		scopeValue.CollectorKind != scope.CollectorKubernetesLive ||
		!isCompleteFreshnessHint(generation.FreshnessHint) ||
		clusterID == "" {
		return nil
	}
	return map[string]any{
		"cluster_id":         clusterID,
		"reconcile_complete": true,
	}
}
