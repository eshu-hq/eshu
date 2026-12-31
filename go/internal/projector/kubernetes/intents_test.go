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

func TestPodTemplateIntentBuildersPreserveContract(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "k8s://prod-us-east-1"
		generationID = "k8s-generation-1"
	)
	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: cloud.KubernetesWarningFactKind, FactID: "warning-first"},
		{
			FactKind:      cloud.KubernetesPodTemplateFactKind,
			FactID:        "pod-template-first",
			CollectorKind: " collector-fallback ",
			SourceRef:     facts.Ref{SourceSystem: " kubernetes-live-source "},
		},
		{
			FactKind:      cloud.KubernetesPodTemplateFactKind,
			FactID:        "pod-template-second",
			CollectorKind: "ignored-collector",
			SourceRef:     facts.Ref{SourceSystem: "ignored-source"},
		},
	})

	tests := []struct {
		name  string
		build func(string, string, projectorintent.FactLookup) (projectorintent.ReducerIntent, bool)
		want  projectorintent.ReducerIntent
	}{
		{
			name:  "correlation",
			build: BuildCorrelationReducerIntent,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesCorrelation,
				EntityKey: "kubernetes_correlation:" + scopeID,
				Reason:    "kubernetes live workload evidence observed",
				FactID:    "pod-template-first", SourceSystem: "kubernetes-live-source",
			},
		},
		{
			name:  "workload materialization",
			build: workloadIntentForScopeID,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesWorkloadMaterialization,
				EntityKey: "kubernetes_workload_materialization:" + scopeID,
				Reason:    "kubernetes live workload pod-template facts observed",
				FactID:    "pod-template-first", SourceSystem: "kubernetes-live-source",
			},
		},
		{
			name:  "correlation materialization shares workload acceptance unit",
			build: BuildCorrelationMaterializationReducerIntent,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesCorrelationMaterialization,
				EntityKey: "kubernetes_workload_materialization:" + scopeID,
				Reason:    "kubernetes live workload pod-template facts observed",
				FactID:    "pod-template-first", SourceSystem: "kubernetes-live-source",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := test.build(scopeID, generationID, lookup)
			if !ok {
				t.Fatal("builder returned ok=false, want true")
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("intent = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestPodTemplateIntentBuildersRejectMissingTrigger(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind: cloud.KubernetesWarningFactKind,
		FactID:   "warning-only",
	}})
	builders := []struct {
		name  string
		build func(string, string, projectorintent.FactLookup) (projectorintent.ReducerIntent, bool)
	}{
		{"correlation", BuildCorrelationReducerIntent},
		{"workload materialization", workloadIntentForScopeID},
		{"correlation materialization", BuildCorrelationMaterializationReducerIntent},
	}
	for _, builder := range builders {
		t.Run(builder.name, func(t *testing.T) {
			t.Parallel()
			got, ok := builder.build("scope", "generation", lookup)
			if ok || !reflect.DeepEqual(got, projectorintent.ReducerIntent{}) {
				t.Fatalf("builder returned (%#v, %t), want zero intent and false", got, ok)
			}
		})
	}
}

func TestPodTemplateIntentSourceFallsBackToTrimmedCollector(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      cloud.KubernetesPodTemplateFactKind,
		FactID:        "pod-template",
		CollectorKind: " kubernetes_live ",
		SourceRef:     facts.Ref{SourceSystem: "   "},
	}})
	got, ok := BuildCorrelationReducerIntent("scope", "generation", lookup)
	if !ok {
		t.Fatal("BuildCorrelationReducerIntent() ok = false, want true")
	}
	if got.SourceSystem != "kubernetes_live" {
		t.Fatalf("SourceSystem = %q, want %q", got.SourceSystem, "kubernetes_live")
	}
}

func TestNamespaceMaterializationIntentPreservesFactAndReconciliationContract(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "k8s://prod-us-east-1"
		generationID = "k8s-generation-namespace"
	)
	namespaceFact := facts.Envelope{
		FactKind:      cloud.KubernetesNamespaceFactKind,
		FactID:        "namespace-first",
		CollectorKind: "ignored-collector",
		SourceRef:     facts.Ref{SourceSystem: " kubernetes-live-source "},
	}
	tests := []struct {
		name       string
		scopeValue scope.IngestionScope
		generation scope.ScopeGeneration
		facts      []facts.Envelope
		want       projectorintent.ReducerIntent
		wantOK     bool
	}{
		{
			name:       "namespace fact",
			scopeValue: scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindCluster},
			generation: scope.ScopeGeneration{GenerationID: generationID},
			facts:      []facts.Envelope{namespaceFact},
			wantOK:     true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live namespace facts observed",
				FactID:    "namespace-first", SourceSystem: "kubernetes-live-source",
			},
		},
		{
			name:       "object fact without namespace fact",
			scopeValue: scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindCluster},
			generation: scope.ScopeGeneration{GenerationID: generationID},
			facts: []facts.Envelope{
				{FactKind: cloud.KubernetesWarningFactKind, FactID: "warning-first"},
				{FactKind: cloud.KubernetesServiceFactKind, FactID: "service-first", SourceRef: facts.Ref{SourceSystem: "kubernetes-live-source"}},
			},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live object facts observed",
				FactID:    "service-first", SourceSystem: "kubernetes-live-source",
			},
		},
		{
			name:       "relationship and warning facts alone in partial snapshot",
			scopeValue: scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindCluster},
			generation: scope.ScopeGeneration{GenerationID: generationID},
			facts: []facts.Envelope{
				{FactKind: cloud.KubernetesRelationshipFactKind, FactID: "rel"},
				{FactKind: cloud.KubernetesWarningFactKind, FactID: "warn"},
			},
		},
		{
			name: "complete empty snapshot",
			scopeValue: scope.IngestionScope{
				ScopeID: scopeID, ScopeKind: scope.KindCluster,
				SourceSystem:  " kubernetes-live-scope ",
				CollectorKind: scope.CollectorKubernetesLive,
				Metadata:      map[string]string{"cluster_id": " prod-us-east-1 "},
			},
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: " complete "},
			wantOK:     true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:       reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey:    "kubernetes_namespace_materialization:" + scopeID,
				Reason:       "complete kubernetes live namespace snapshot observed",
				SourceSystem: "kubernetes-live-scope",
				Payload:      map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true},
			},
		},
		{
			name:       "complete digest empty snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:       reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey:    "kubernetes_namespace_materialization:" + scopeID,
				Reason:       "complete kubernetes live namespace snapshot observed",
				SourceSystem: "kubernetes_live",
				Payload:      map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true},
			},
		},
		{
			name:       "complete digest empty snapshot with surrounding whitespace",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "  complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  ",
			},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:       reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey:    "kubernetes_namespace_materialization:" + scopeID,
				Reason:       "complete kubernetes live namespace snapshot observed",
				SourceSystem: "kubernetes_live",
				Payload:      map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true},
			},
		},
		{
			name: "namespace fact in complete snapshot",
			scopeValue: scope.IngestionScope{
				ScopeID: scopeID, ScopeKind: scope.KindCluster,
				SourceSystem:  "kubernetes_live",
				CollectorKind: scope.CollectorKubernetesLive,
				Metadata:      map[string]string{"cluster_id": " prod-us-east-1 "},
			},
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete",
			},
			facts:  []facts.Envelope{namespaceFact},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live namespace facts observed",
				FactID:    "namespace-first", SourceSystem: "kubernetes-live-source",
				Payload: map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true},
			},
		},
		{
			name:       "namespace fact in complete digest snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
			facts:  []facts.Envelope{namespaceFact},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live namespace facts observed",
				FactID:    "namespace-first", SourceSystem: "kubernetes-live-source",
				Payload: map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true},
			},
		},
		{
			name:       "complete hint with empty digest suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:"},
		},
		{
			name:       "complete hint with whitespace digest suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:   "},
		},
		{
			name:       "complete hint with non-sha256 suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:not-a-sha256-digest"},
		},
		{
			name:       "complete hint with uppercase hex suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete:E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855",
			},
		},
		{
			name:       "complete hint with 63-char lowercase hex suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b85",
			},
		},
		{
			name:       "complete hint with 65-char lowercase hex suffix rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b8550",
			},
		},
		{
			name:       "namespace fact with empty complete digest suffix does not reconcile",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:"},
			facts:      []facts.Envelope{namespaceFact},
			wantOK:     true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live namespace facts observed",
				FactID:    "namespace-first", SourceSystem: "kubernetes-live-source",
				Payload: map[string]any{"cluster_id": "prod-us-east-1"},
			},
		},
		{
			name:       "partial empty snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "partial"},
		},
		{
			name:       "partial digest empty snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "partial:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
		},
		{
			name:       "namespace fact in partial digest snapshot does not reconcile",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{
				GenerationID:  generationID,
				FreshnessHint: "partial:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
			facts:  []facts.Envelope{namespaceFact},
			wantOK: true,
			want: projectorintent.ReducerIntent{
				ScopeID: scopeID, GenerationID: generationID,
				Domain:    reducer.DomainKubernetesNamespaceMaterialization,
				EntityKey: "kubernetes_namespace_materialization:" + scopeID,
				Reason:    "kubernetes live namespace facts observed",
				FactID:    "namespace-first", SourceSystem: "kubernetes-live-source",
				Payload: map[string]any{"cluster_id": "prod-us-east-1"},
			},
		},
		{
			name:       "empty freshness hint empty snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: ""},
		},
		{
			name:       "unrelated freshness hint empty snapshot",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "snapshot:v1:abc123"},
		},
		{
			name:       "complete prefix without colon rejected",
			scopeValue: completeKubernetesScope(scopeID, "prod-us-east-1"),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "completely"},
		},
		{
			name:       "complete snapshot with blank cluster id",
			scopeValue: completeKubernetesScope(scopeID, "   "),
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete"},
		},
		{
			name: "complete snapshot with wrong collector",
			scopeValue: scope.IngestionScope{
				ScopeID: scopeID, ScopeKind: scope.KindCluster,
				CollectorKind: scope.CollectorGit,
				Metadata:      map[string]string{"cluster_id": "prod-us-east-1"},
			},
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete"},
		},
		{
			name: "complete snapshot with wrong scope kind",
			scopeValue: scope.IngestionScope{
				ScopeID: scopeID, ScopeKind: scope.KindRepository,
				CollectorKind: scope.CollectorKubernetesLive,
				Metadata:      map[string]string{"cluster_id": "prod-us-east-1"},
			},
			generation: scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, ok := BuildNamespaceMaterializationReducerIntent(
				test.scopeValue,
				test.generation,
				projectorintent.NewFactLookup(test.facts),
			)
			if ok != test.wantOK || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("builder returned (%#v, %t), want (%#v, %t)", got, ok, test.want, test.wantOK)
			}
		})
	}
}

func completeKubernetesScope(scopeID, clusterID string) scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scope.KindCluster,
		SourceSystem:  "kubernetes_live",
		CollectorKind: scope.CollectorKubernetesLive,
		Metadata:      map[string]string{"cluster_id": clusterID},
	}
}

// workloadIntentForScopeID adapts BuildWorkloadMaterializationReducerIntent to
// the scope-ID builder shape the shared pod-template tables use, with a
// partial generation so only a fact can trigger it.
func workloadIntentForScopeID(scopeID, generationID string, lookup projectorintent.FactLookup) (projectorintent.ReducerIntent, bool) {
	return BuildWorkloadMaterializationReducerIntent(
		scope.IngestionScope{ScopeID: scopeID},
		scope.ScopeGeneration{GenerationID: generationID},
		lookup,
	)
}

func TestBuildWorkloadMaterializationReducerIntentCarriesReconcileCompletePayload(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "k8s://prod-us-east-1"
		generationID = "k8s-generation-2"
	)
	podFact := facts.Envelope{
		FactKind:  cloud.KubernetesPodTemplateFactKind,
		FactID:    "pod-1",
		SourceRef: facts.Ref{SourceSystem: "kubernetes_live"},
	}

	t.Run("complete_snapshot_with_fact_sets_reconcile_complete", func(t *testing.T) {
		t.Parallel()
		got, ok := BuildWorkloadMaterializationReducerIntent(
			completeKubernetesScope(scopeID, "prod-us-east-1"),
			scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete"},
			projectorintent.NewFactLookup([]facts.Envelope{podFact}),
		)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true}
		if !reflect.DeepEqual(got.Payload, want) {
			t.Fatalf("Payload = %#v, want %#v", got.Payload, want)
		}
	})

	t.Run("complete_empty_snapshot_sets_reconcile_complete", func(t *testing.T) {
		t.Parallel()
		got, ok := BuildWorkloadMaterializationReducerIntent(
			completeKubernetesScope(scopeID, "prod-us-east-1"),
			scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "complete:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
			projectorintent.NewFactLookup(nil),
		)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := map[string]any{"cluster_id": "prod-us-east-1", "reconcile_complete": true}
		if !reflect.DeepEqual(got.Payload, want) {
			t.Fatalf("Payload = %#v, want %#v", got.Payload, want)
		}
	})

	t.Run("partial_snapshot_omits_reconcile_complete", func(t *testing.T) {
		t.Parallel()
		got, ok := BuildWorkloadMaterializationReducerIntent(
			completeKubernetesScope(scopeID, "prod-us-east-1"),
			scope.ScopeGeneration{GenerationID: generationID, FreshnessHint: "partial"},
			projectorintent.NewFactLookup([]facts.Envelope{podFact}),
		)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := map[string]any{"cluster_id": "prod-us-east-1"}
		if !reflect.DeepEqual(got.Payload, want) {
			t.Fatalf("Payload = %#v, want %#v", got.Payload, want)
		}
	})
}
