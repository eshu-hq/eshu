// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestTopologyMaterializationIntentContract(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "k8s://prod-us-east-1"
		generationID = "k8s-generation-topology"
		digest       = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	podTemplate := facts.Envelope{
		FactKind:  cloud.KubernetesPodTemplateFactKind,
		FactID:    "pod-template-first",
		SourceRef: facts.Ref{SourceSystem: "kubernetes-live-source"},
	}
	service := facts.Envelope{FactKind: cloud.KubernetesServiceFactKind, FactID: "service-first"}
	clusterScope := scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scope.KindCluster,
		CollectorKind: scope.CollectorKubernetesLive,
		Metadata:      map[string]string{"cluster_id": "prod-us-east-1"},
	}
	base := projectorintent.ReducerIntent{
		ScopeID: scopeID, GenerationID: generationID,
		Domain: reducer.DomainKubernetesTopologyMaterialization,
		// The topology edges anchor on KubernetesWorkload nodes, so the
		// intent carries the workload domain's acceptance unit and the
		// claim gate waits on that phase.
		EntityKey:    "kubernetes_workload_materialization:" + scopeID,
		Reason:       "kubernetes live workload pod-template facts observed",
		FactID:       "pod-template-first",
		SourceSystem: "kubernetes-live-source",
	}
	partialCluster := base
	partialCluster.Payload = map[string]any{"cluster_id": "prod-us-east-1"}
	complete := base
	complete.Payload = map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true}
	// A generation with services but no pods still projects Service and
	// Ingress topology, and a complete empty snapshot must still reach the
	// handler so it retracts the edges of objects that disappeared.
	serviceOnly := complete
	serviceOnly.Reason, serviceOnly.FactID, serviceOnly.SourceSystem = "kubernetes live object facts observed", "service-first", ""
	emptyComplete := complete
	emptyComplete.Reason, emptyComplete.FactID, emptyComplete.SourceSystem = "complete kubernetes live snapshot observed", "", "kubernetes_live"
	warning := facts.Envelope{FactKind: cloud.KubernetesWarningFactKind, FactID: "warning-only"}

	tests := []struct {
		name       string
		scopeValue scope.IngestionScope
		hint       string
		facts      []facts.Envelope
		want       projectorintent.ReducerIntent
		wantOK     bool
	}{
		{name: "partial snapshot", scopeValue: clusterScope, hint: "partial", facts: []facts.Envelope{service, podTemplate}, want: partialCluster, wantOK: true},
		{name: "partial digest snapshot", scopeValue: clusterScope, hint: "partial:" + digest, facts: []facts.Envelope{service, podTemplate}, want: partialCluster, wantOK: true},
		{
			name:       "partial snapshot without cluster_id has nil payload",
			scopeValue: scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindCluster, CollectorKind: scope.CollectorKubernetesLive},
			hint:       "partial", facts: []facts.Envelope{podTemplate}, want: base, wantOK: true,
		},
		{name: "complete legacy hint", scopeValue: clusterScope, hint: "complete", facts: []facts.Envelope{podTemplate}, want: complete, wantOK: true},
		{name: "complete digest hint", scopeValue: clusterScope, hint: "complete:" + digest, facts: []facts.Envelope{podTemplate}, want: complete, wantOK: true},
		{
			name:       "complete hint without cluster_id stays partial",
			scopeValue: scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindCluster, CollectorKind: scope.CollectorKubernetesLive},
			hint:       "complete", facts: []facts.Envelope{podTemplate}, want: base, wantOK: true,
		},
		{name: "service without pod template", scopeValue: clusterScope, hint: "complete", facts: []facts.Envelope{service}, want: serviceOnly, wantOK: true},
		{name: "empty complete snapshot", scopeValue: clusterScope, hint: "complete", want: emptyComplete, wantOK: true},
		{name: "empty partial snapshot", scopeValue: clusterScope, hint: "partial"},
		{name: "warning only partial snapshot", scopeValue: clusterScope, hint: "partial", facts: []facts.Envelope{warning}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := BuildTopologyMaterializationReducerIntent(
				tt.scopeValue,
				scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: tt.hint},
				projectorintent.NewFactLookup(tt.facts),
			)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("intent = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// TestTopologyIntentSharesWorkloadAcceptanceUnit pins the readiness join: the
// topology intent and the workload-materialization intent built from the same
// generation carry the same entity key.
func TestTopologyIntentSharesWorkloadAcceptanceUnit(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{ScopeID: "k8s://c1", ScopeKind: scope.KindCluster}
	generation := scope.ScopeGeneration{GenerationID: "g1"}
	lookup := projectorintent.NewFactLookup([]facts.Envelope{{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p1"}})

	topology, ok := BuildTopologyMaterializationReducerIntent(scopeValue, generation, lookup)
	if !ok {
		t.Fatal("topology intent not built")
	}
	workload, ok := BuildWorkloadMaterializationReducerIntent(scopeValue, generation, lookup)
	if !ok {
		t.Fatal("workload intent not built")
	}
	if topology.EntityKey != workload.EntityKey {
		t.Fatalf("topology entity key %q != workload entity key %q", topology.EntityKey, workload.EntityKey)
	}
}

// TestTopologyIntentNeverOutlivesWorkloadIntent pins the claim-gate pairing:
// the topology intent waits on the canonical-nodes phase the workload intent
// publishes (even for an empty generation), so every generation that builds a
// topology intent must also build the workload intent under the same key, or
// the topology intent can never claim.
func TestTopologyIntentNeverOutlivesWorkloadIntent(t *testing.T) {
	t.Parallel()

	clusterScope := scope.IngestionScope{
		ScopeID: "k8s://c1", ScopeKind: scope.KindCluster, CollectorKind: scope.CollectorKubernetesLive,
		Metadata: map[string]string{"cluster_id": "c1"},
	}
	inputs := []struct {
		name  string
		hint  string
		facts []facts.Envelope
	}{
		{"pod template", "partial", []facts.Envelope{{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p"}}},
		{"service only", "partial", []facts.Envelope{{FactKind: cloud.KubernetesServiceFactKind, FactID: "s"}}},
		{"platform resource only", "partial", []facts.Envelope{{FactKind: cloud.KubernetesPlatformResourceFactKind, FactID: "pr"}}},
		{"empty complete", "complete", nil},
		{"empty partial", "partial", nil},
		{"warning only", "partial", []facts.Envelope{{FactKind: cloud.KubernetesWarningFactKind, FactID: "w"}}},
	}
	for _, in := range inputs {
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			generation := scope.ScopeGeneration{GenerationID: "g1", FreshnessHint: in.hint}
			lookup := projectorintent.NewFactLookup(in.facts)
			topology, topologyOK := BuildTopologyMaterializationReducerIntent(clusterScope, generation, lookup)
			workload, workloadOK := BuildWorkloadMaterializationReducerIntent(clusterScope, generation, lookup)
			if topologyOK != workloadOK {
				t.Fatalf("topology ok = %v, workload ok = %v; the pair must agree", topologyOK, workloadOK)
			}
			if topologyOK && topology.EntityKey != workload.EntityKey {
				t.Fatalf("topology key %q != workload key %q", topology.EntityKey, workload.EntityKey)
			}
		})
	}
}

func TestReconcileSnapshotPayloadDerivesClusterIDFromFacts(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "kubernetes_live:deadbeef"
		generationID = "component-generation:abc123"
		digest       = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)
	satelliteScope := scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scope.KindCluster,
		CollectorKind: scope.CollectorKubernetesLive,
		Metadata: map[string]string{
			"instance_id":  "k8s-live-cx-qa",
			"component_id": "dev.eshu.collector.kubernetes-live",
		},
	}

	t.Run("partial and complete satellite snapshots derive trimmed cluster_id across fact kinds", func(t *testing.T) {
		t.Parallel()

		factSet := []facts.Envelope{
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "pod-nonstring", Payload: map[string]any{"cluster_id": 42}},
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "pod-blank", Payload: map[string]any{"cluster_id": "   "}},
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "pod-1", Payload: map[string]any{"cluster_id": " qa-cluster "}},
			{FactKind: cloud.KubernetesGitOpsApplicationFactKind, FactID: "app-1", Payload: map[string]any{"cluster_id": "qa-cluster"}},
		}
		lookup := projectorintent.NewFactLookup(factSet)

		partialGen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "partial:" + digest}
		wantPartial := map[string]any{"cluster_id": "qa-cluster"}
		topoPartial, ok := BuildTopologyMaterializationReducerIntent(satelliteScope, partialGen, lookup)
		if !ok || !reflect.DeepEqual(topoPartial.Payload, wantPartial) {
			t.Fatalf("partial topology = (%#v, %v), want payload %#v", topoPartial.Payload, ok, wantPartial)
		}
		nsPartial, ok := BuildNamespaceMaterializationReducerIntent(satelliteScope, partialGen, lookup)
		if !ok || !reflect.DeepEqual(nsPartial.Payload, wantPartial) {
			t.Fatalf("partial namespace = (%#v, %v), want payload %#v", nsPartial.Payload, ok, wantPartial)
		}

		completeGen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:" + digest}
		wantComplete := map[string]any{"cluster_id": "qa-cluster", "reconcile_complete": true}
		topoComplete, ok := BuildTopologyMaterializationReducerIntent(satelliteScope, completeGen, lookup)
		if !ok || !reflect.DeepEqual(topoComplete.Payload, wantComplete) {
			t.Fatalf("complete topology = (%#v, %v), want payload %#v", topoComplete.Payload, ok, wantComplete)
		}
		nsComplete, ok := BuildNamespaceMaterializationReducerIntent(satelliteScope, completeGen, lookup)
		if !ok || !reflect.DeepEqual(nsComplete.Payload, wantComplete) {
			t.Fatalf("complete namespace = (%#v, %v), want payload %#v", nsComplete.Payload, ok, wantComplete)
		}
	})

	t.Run("warning-only satellite snapshot triggers on complete and skips on partial", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{{
			FactKind: cloud.KubernetesWarningFactKind,
			FactID:   "warn-1",
			Payload:  map[string]any{"cluster_id": "qa-cluster"},
		}})
		partialGen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "partial:" + digest}
		if _, ok := BuildTopologyMaterializationReducerIntent(satelliteScope, partialGen, lookup); ok {
			t.Fatal("partial warning-only topology intent should not build")
		}
		if _, ok := BuildWorkloadMaterializationReducerIntent(satelliteScope, partialGen, lookup); ok {
			t.Fatal("partial warning-only workload intent should not build")
		}
		if _, ok := BuildNamespaceMaterializationReducerIntent(satelliteScope, partialGen, lookup); ok {
			t.Fatal("partial warning-only namespace intent should not build")
		}

		completeGen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:" + digest}
		topo, topoOK := BuildTopologyMaterializationReducerIntent(satelliteScope, completeGen, lookup)
		wl, wlOK := BuildWorkloadMaterializationReducerIntent(satelliteScope, completeGen, lookup)
		ns, nsOK := BuildNamespaceMaterializationReducerIntent(satelliteScope, completeGen, lookup)
		if !topoOK || !wlOK || !nsOK {
			t.Fatalf("complete warning-only intents = (topo=%v, wl=%v, ns=%v), want all true", topoOK, wlOK, nsOK)
		}
		if topo.EntityKey != wl.EntityKey {
			t.Fatalf("topology key %q != workload key %q", topo.EntityKey, wl.EntityKey)
		}
		want := map[string]any{"cluster_id": "qa-cluster", "reconcile_complete": true}
		if !reflect.DeepEqual(topo.Payload, want) || !reflect.DeepEqual(ns.Payload, want) {
			t.Fatalf("complete payloads = (%#v, %#v), want %#v", topo.Payload, ns.Payload, want)
		}
	})

	t.Run("conflicting fact cluster_id fails closed within and across fact kinds", func(t *testing.T) {
		t.Parallel()

		sameKindConflict := projectorintent.NewFactLookup([]facts.Envelope{
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p1", Payload: map[string]any{"cluster_id": "cluster-a"}},
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p2", Payload: map[string]any{"cluster_id": "cluster-a"}},
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p3", Payload: map[string]any{"cluster_id": "cluster-b"}},
		})
		crossKindConflict := projectorintent.NewFactLookup([]facts.Envelope{
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p1", Payload: map[string]any{"cluster_id": "cluster-a"}},
			{FactKind: cloud.KubernetesServiceFactKind, FactID: "s1", Payload: map[string]any{"cluster_id": "cluster-b"}},
		})
		completeGen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:" + digest}
		for name, lookup := range map[string]projectorintent.FactLookup{
			"same_kind":  sameKindConflict,
			"cross_kind": crossKindConflict,
		} {
			got, ok := BuildTopologyMaterializationReducerIntent(satelliteScope, completeGen, lookup)
			if !ok || got.Payload != nil {
				t.Fatalf("%s conflict: got (%#v, %v), want nil payload", name, got.Payload, ok)
			}
			ns, ok := BuildNamespaceMaterializationReducerIntent(satelliteScope, completeGen, lookup)
			if !ok || ns.Payload != nil {
				t.Fatalf("%s conflict namespace: got (%#v, %v), want nil payload", name, ns.Payload, ok)
			}
		}
	})

	t.Run("explicit metadata takes precedence and non-cluster scopes stay nil", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{FactKind: cloud.KubernetesPodTemplateFactKind, FactID: "p1", Payload: map[string]any{"cluster_id": "from-fact"}},
		})
		gen := scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "partial"}

		withMeta := satelliteScope
		withMeta.Metadata = map[string]string{"cluster_id": "from-meta"}
		got, ok := BuildTopologyMaterializationReducerIntent(withMeta, gen, lookup)
		if !ok || got.Payload["cluster_id"] != "from-meta" {
			t.Fatalf("explicit metadata = (%#v, %v), want from-meta", got.Payload, ok)
		}

		nonCluster := satelliteScope
		nonCluster.ScopeKind = scope.KindRepository
		got, ok = BuildTopologyMaterializationReducerIntent(nonCluster, gen, lookup)
		if !ok || got.Payload != nil {
			t.Fatalf("non-cluster scope = (%#v, %v), want nil payload", got.Payload, ok)
		}

		otherCollector := satelliteScope
		otherCollector.CollectorKind = scope.CollectorGit
		got, ok = BuildTopologyMaterializationReducerIntent(otherCollector, gen, lookup)
		if !ok || got.Payload != nil {
			t.Fatalf("non-k8s-live collector = (%#v, %v), want nil payload", got.Payload, ok)
		}
	})
}
