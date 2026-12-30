// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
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
	intent.Payload = reconcileSnapshotPayload(scopeValue, generation, lookup)
	return intent, true
}

// reconcileSnapshotPayload returns the snapshot metadata payload for a
// kubernetes_live cluster scope with a known cluster_id, or nil for any other
// scope. Complete snapshots carry both cluster_id and reconcile_complete=true;
// partial snapshots carry only cluster_id so cluster-wide edge retraction and
// ownership pruning remain strictly gated on reconcile_complete=true.
func reconcileSnapshotPayload(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) map[string]any {
	if scopeValue.ScopeKind != scope.KindCluster ||
		scopeValue.CollectorKind != scope.CollectorKubernetesLive {
		return nil
	}
	clusterID := resolveSnapshotClusterID(scopeValue, lookup)
	if clusterID == "" {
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

// resolveSnapshotClusterID returns the cluster_id for a kubernetes_live cluster
// scope. Explicit scope.Metadata["cluster_id"] takes precedence (preserving
// empty complete-snapshot retraction when a cluster has zero live objects).
// When scope metadata omits cluster_id (for example, satellite scopes committed
// via extensionhost with only instance_id and component_id), it derives
// cluster_id fail-closed from the generation's live Kubernetes facts: every
// non-empty string Payload["cluster_id"] across KubernetesLiveFactKinds must
// agree on one trimmed value, or "" is returned.
func resolveSnapshotClusterID(scopeValue scope.IngestionScope, lookup projectorintent.FactLookup) string {
	if clusterID := strings.TrimSpace(scopeValue.Metadata["cluster_id"]); clusterID != "" {
		return clusterID
	}
	if lookup.Empty() {
		return ""
	}
	found := ""
	conflict := false
	for _, kind := range cloud.KubernetesLiveFactKinds() {
		lookup.ForEachOfKind(kind, func(env facts.Envelope) bool {
			if raw, ok := env.Payload["cluster_id"].(string); ok {
				if cid := strings.TrimSpace(raw); cid != "" {
					if found == "" {
						found = cid
					} else if found != cid {
						conflict = true
					}
				}
			}
			return !conflict
		})
		if conflict {
			return ""
		}
	}
	return found
}

// isCompleteClusterSnapshot reports whether scopeValue and generation describe
// a complete kubernetes_live cluster snapshot with a known cluster_id.
func isCompleteClusterSnapshot(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) bool {
	payload := reconcileSnapshotPayload(scopeValue, generation, lookup)
	complete, _ := payload["reconcile_complete"].(bool)
	return complete
}
