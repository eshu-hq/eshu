// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// BuildWorkloadMaterializationReducerIntent builds one
// kubernetes_workload_materialization reducer intent per scope generation that
// observed any live Kubernetes object or is a complete cluster snapshot. The
// additive domain materializes the pod-template facts into canonical
// KubernetesWorkload nodes (keyed by the collector-emitted object_id) and then
// publishes the kubernetes_workload_uid canonical-nodes phase, even for a
// generation with no pod template. The RUNS_IMAGE edge slice (#388) and the
// topology slice (#12231) both gate on that phase.
//
// The trigger matches BuildTopologyMaterializationReducerIntent exactly: a
// topology intent without its workload intent would wait on a phase nobody
// publishes and never claim. One intent per scope generation matches the
// per-scope conflict domain; the handler's FactLoader reads every pod template
// in the generation.
func BuildWorkloadMaterializationReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	intent, ok := buildLiveObjectReducerIntent(
		scopeValue, generation, lookup,
		reducer.DomainKubernetesWorkloadMaterialization,
		workloadMaterializationAcceptanceUnit(scopeValue.ScopeID),
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	intent.Payload = reconcileSnapshotPayload(scopeValue, generation, lookup)
	return intent, true
}

// buildLiveObjectReducerIntent builds the scope-keyed intent shared by the
// workload-node and topology domains. A pod template is the preferred trigger
// fact; any other live object fact triggers next; a complete cluster snapshot
// with no object at all still triggers so the reducer can retract what
// disappeared. A partial generation with no object builds nothing.
func buildLiveObjectReducerIntent(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	lookup projectorintent.FactLookup,
	domain reducercontract.Domain,
	entityKey string,
) (projectorintent.ReducerIntent, bool) {
	if intent, ok := buildPodTemplateReducerIntent(scopeValue.ScopeID, generation.GenerationID, lookup, domain, entityKey); ok {
		return intent, true
	}
	intent := projectorintent.ReducerIntent{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: generation.GenerationID,
		Domain:       domain,
		EntityKey:    entityKey,
	}
	if envelope, ok := firstObjectFact(lookup); ok {
		intent.Reason = "kubernetes live object facts observed"
		intent.FactID = envelope.FactID
		intent.SourceSystem = projectorintent.SourceSystem(envelope)
		return intent, true
	}
	if !isCompleteClusterSnapshot(scopeValue, generation, lookup) {
		return projectorintent.ReducerIntent{}, false
	}
	intent.Reason = "complete kubernetes live snapshot observed"
	intent.SourceSystem = strings.TrimSpace(scopeValue.SourceSystem)
	if intent.SourceSystem == "" {
		intent.SourceSystem = string(scopeValue.CollectorKind)
	}
	return intent, true
}

// workloadMaterializationAcceptanceUnit is the readiness acceptance
// unit (reducer-intent entity_key) under which the workload-materialization
// domain publishes its kubernetes_workload_uid canonical-nodes phase. The edge
// domain reuses this exact value so the claim-query readiness gate matches; see
// BuildCorrelationMaterializationReducerIntent.
func workloadMaterializationAcceptanceUnit(scopeID string) string {
	return "kubernetes_workload_materialization:" + scopeID
}

// buildPodTemplateReducerIntent builds one scope-keyed reducer intent
// for an additive Kubernetes domain triggered by the live-workload pod-template
// fact. The two pod-template-driven domains (workload-node materialization and
// the RUNS_IMAGE edge) share an identical trigger, reason, and source system and
// differ only by domain and acceptance unit, so they funnel through this helper.
// Returns ok=false when the generation observed no live workload.
func buildPodTemplateReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
	domain reducercontract.Domain,
	entityKey string,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKind(cloud.KubernetesPodTemplateFactKind)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       domain,
		EntityKey:    entityKey,
		Reason:       "kubernetes live workload pod-template facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// BuildCorrelationMaterializationReducerIntent builds one
// kubernetes_correlation_materialization reducer intent per scope generation that
// observed a live Kubernetes workload. That additive graph-write domain promotes
// the exact image correlation decisions into canonical RUNS_IMAGE edges between
// the live KubernetesWorkload node and the digest-addressed OCI source node. Like
// the workload-node materialization intent above, it had no projector builder, so
// the handler was registered and wired but never received an intent and no
// RUNS_IMAGE edge ever formed. It gates on the canonical-nodes-committed
// readiness phase, so it safely resolves in a later drain once the workload and
// OCI nodes commit.
func BuildCorrelationMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	// The readiness gate matches this intent's acceptance unit (its entity_key)
	// against the kubernetes_workload_uid canonical-nodes phase the
	// workload-materialization domain publishes. That phase's acceptance unit is
	// the workload intent's entity_key, so the edge intent must carry the SAME key
	// (the node domain's), not its own — mirroring how workload_cloud_relationship
	// keys off "aws_resource_materialization:<scope>". Using a distinct key here
	// leaves the edge permanently unclaimable (the gate never matches).
	return buildPodTemplateReducerIntent(
		scopeID, generationID, lookup,
		reducer.DomainKubernetesCorrelationMaterialization,
		workloadMaterializationAcceptanceUnit(scopeID),
	)
}
