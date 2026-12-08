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

// BuildNamespaceMaterializationReducerIntent builds one
// kubernetes_namespace_materialization intent for each scope generation that
// contains live namespace facts, any other live object fact (#12230: the
// reducer also projects every object into kubernetes_live_objects_current,
// so a generation whose namespaces were forbidden still projects), or is a
// complete Kubernetes live snapshot
// (FreshnessHint equal to legacy "complete" or the satellite digest format
// "complete:<64-lowercase-hex-sha256>" from
// eshu-hq/eshu-collector-kubernetes-live#38). The reducer handler loads every namespace fact in that
// generation, so the projector emits one scope-keyed intent rather than one
// work item per namespace. Complete snapshots return an intent even when empty
// so the reducer can retract namespaces that disappeared; partial empty
// snapshots never retract.
func BuildNamespaceMaterializationReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, hasNamespaceFact := lookup.FirstOfKind(cloud.KubernetesNamespaceFactKind)
	objectEnvelope, hasObjectFact := firstObjectFact(lookup)
	clusterID := strings.TrimSpace(scopeValue.Metadata["cluster_id"])
	reconcileComplete := scopeValue.ScopeKind == scope.KindCluster &&
		scopeValue.CollectorKind == scope.CollectorKubernetesLive &&
		isCompleteFreshnessHint(generation.FreshnessHint) &&
		clusterID != ""
	if !hasNamespaceFact && !hasObjectFact && !reconcileComplete {
		return projectorintent.ReducerIntent{}, false
	}

	factID := ""
	sourceSystem := strings.TrimSpace(scopeValue.SourceSystem)
	if sourceSystem == "" {
		sourceSystem = string(scopeValue.CollectorKind)
	}
	reason := "complete kubernetes live namespace snapshot observed"
	switch {
	case hasNamespaceFact:
		factID = envelope.FactID
		sourceSystem = projectorintent.SourceSystem(envelope)
		reason = "kubernetes live namespace facts observed"
	case hasObjectFact:
		factID = objectEnvelope.FactID
		sourceSystem = projectorintent.SourceSystem(objectEnvelope)
		reason = "kubernetes live object facts observed"
	}
	var payload map[string]any
	if reconcileComplete {
		payload = map[string]any{
			"cluster_id":         clusterID,
			"reconcile_complete": true,
		}
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       reducer.DomainKubernetesNamespaceMaterialization,
		EntityKey:    "kubernetes_namespace_materialization:" + scopeValue.ScopeID,
		Reason:       reason,
		FactID:       factID,
		SourceSystem: sourceSystem,
		Payload:      payload,
	}, true
}

// firstObjectFact returns the first non-namespace kubernetes_live object fact
// in emission order. Relationship and warning facts describe no object and
// never trigger the intent on their own.
func firstObjectFact(lookup projectorintent.FactLookup) (facts.Envelope, bool) {
	for _, kind := range cloud.KubernetesLiveFactKinds() {
		switch kind {
		case cloud.KubernetesNamespaceFactKind, cloud.KubernetesRelationshipFactKind, cloud.KubernetesWarningFactKind:
			continue
		}
		if envelope, ok := lookup.FirstOfKind(kind); ok {
			return envelope, true
		}
	}
	return facts.Envelope{}, false
}

// isCompleteFreshnessHint reports whether hint marks a complete Kubernetes live
// cluster snapshot: either legacy "complete" (in-tree collector) or
// "complete:<64-lowercase-hex-sha256>" (eshu-collector-kubernetes-live#38).
func isCompleteFreshnessHint(hint string) bool {
	trimmed := strings.TrimSpace(hint)
	if trimmed == "complete" {
		return true
	}
	suffix, ok := strings.CutPrefix(trimmed, "complete:")
	return ok && isLowerHexSHA256(suffix)
}

func isLowerHexSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
