// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"strings"
	"testing"
	"time"

	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func kubernetesWarningEnvelope(factID, clusterID, reason, resourceScope string) facts.Envelope {
	payload := map[string]any{
		"cluster_id": clusterID,
		"reason":     reason,
	}
	if resourceScope != "" {
		payload["resource_scope"] = resourceScope
	}
	return facts.Envelope{
		FactKind: cloud.KubernetesWarningFactKind,
		FactID:   factID,
		Payload:  payload,
	}
}

type kindFilteringFactLoader struct {
	envelopes   []facts.Envelope
	loadedKinds []string
}

func (l *kindFilteringFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func (l *kindFilteringFactLoader) ListFactsByKind(_ context.Context, _, _ string, factKinds []string) ([]facts.Envelope, error) {
	l.loadedKinds = append([]string(nil), factKinds...)
	allowed := make(map[string]struct{}, len(factKinds))
	for _, k := range factKinds {
		allowed[k] = struct{}{}
	}
	out := make([]facts.Envelope, 0, len(l.envelopes))
	for _, env := range l.envelopes {
		if _, ok := allowed[env.FactKind]; ok {
			out = append(out, env)
		}
	}
	return out, nil
}

func TestKubernetesWorkloadMaterializationPartialSnapshotWarningGatedRetraction(t *testing.T) {
	t.Parallel()

	t2 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	t.Run("partial_snapshot_with_safe_non_workload_warnings_retracts_after_write", func(t *testing.T) {
		t.Parallel()
		pod := kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))
		pod.ObservedAt = t2
		writer := &recordingKubernetesWorkloadNodeWriter{}
		publisher := &recordingGraphProjectionPhasePublisher{}
		loader := &kindFilteringFactLoader{envelopes: []facts.Envelope{
			pod,
			kubernetesWarningEnvelope("w-1", "prod-eks", "forbidden_resource", "crossplane_composites"),
			kubernetesWarningEnvelope("w-2", "prod-eks", "partial_list", "crossplane_managed_resources"),
			kubernetesWarningEnvelope("w-3", "prod-eks", "forbidden_resource", "clusterroles"),
			kubernetesWarningEnvelope("w-4", "prod-eks", "invalid_owner_reference", "functionrevision"),
			{
				FactKind:    cloud.KubernetesWarningFactKind,
				FactID:      "w-tombstone",
				IsTombstone: true,
				Payload:     map[string]any{"cluster_id": "prod-eks", "reason": "forbidden_resource", "resource_scope": "pods"},
			},
		}}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader:     loader,
			NodeWriter:     writer,
			PhasePublisher: publisher,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-safe",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(loader.loadedKinds) != 2 || loader.loadedKinds[0] != cloud.KubernetesPodTemplateFactKind || loader.loadedKinds[1] != cloud.KubernetesWarningFactKind {
			t.Fatalf("loadedKinds = %v, want [%s %s]", loader.loadedKinds, cloud.KubernetesPodTemplateFactKind, cloud.KubernetesWarningFactKind)
		}
		if len(writer.events) != 2 || writer.events[0] != "write" || writer.events[1] != "retract" {
			t.Fatalf("events = %v, want [write retract]", writer.events)
		}
		retract := writer.retractCalls[0]
		if retract.clusterID != "prod-eks" || retract.scopeID != "k8s://prod-eks" || retract.generationID != "gen-2" || retract.evidenceSource != kubernetesWorkloadEvidenceSource {
			t.Fatalf("retract call = %+v", retract)
		}
		wantFence := t2.UTC().Format(payloadcore.SourceOrderKeyTimestampLayout) + "}"
		if retract.maxSourceOrderKey != wantFence {
			t.Fatalf("maxSourceOrderKey = %q, want %q", retract.maxSourceOrderKey, wantFence)
		}
		if !strings.Contains(res.EvidenceSummary, "from 1 pod-template fact(s)") {
			t.Fatalf("EvidenceSummary = %q, want pod-template fact count = 1", res.EvidenceSummary)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=applied_partial") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=applied_partial", res.EvidenceSummary)
		}
		if len(publisher.calls) != 1 {
			t.Fatalf("publisher.calls = %d, want 1", len(publisher.calls))
		}
	})

	t.Run("partial_snapshot_with_only_tombstoned_warning_fails_closed", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &kindFilteringFactLoader{envelopes: []facts.Envelope{
				kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
				{
					FactKind:    cloud.KubernetesWarningFactKind,
					FactID:      "w-tombstone-only",
					IsTombstone: true,
					Payload:     map[string]any{"cluster_id": "prod-eks", "reason": "forbidden_resource", "resource_scope": "crossplane_composites"},
				},
			}},
			NodeWriter: writer,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-tombstone-only",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 0 {
			t.Fatalf("retractCalls = %d, want 0 when only warning is tombstoned", len(writer.retractCalls))
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=not_requested") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=not_requested", res.EvidenceSummary)
		}
	})

	t.Run("partial_snapshot_blocks_retract_on_workload_unknown_blank_or_namespace_warnings", func(t *testing.T) {
		t.Parallel()
		unsafeScopes := []string{
			"pods", "deployments", "replicasets", "statefulsets",
			"daemonsets", "jobs", "cronjobs", "namespaces", "", "unknown_scope",
		}
		for _, scope := range unsafeScopes {
			t.Run("scope_"+scope, func(t *testing.T) {
				t.Parallel()
				writer := &recordingKubernetesWorkloadNodeWriter{}
				handler := KubernetesWorkloadMaterializationHandler{
					FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
						kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
						kubernetesWarningEnvelope("w-safe", "prod-eks", "forbidden_resource", "crossplane_composites"),
						kubernetesWarningEnvelope("w-unsafe", "prod-eks", "forbidden_resource", scope),
					}},
					NodeWriter: writer,
				}
				res, err := handler.Handle(context.Background(), reducercontract.Intent{
					IntentID:     "intent-partial-unsafe",
					ScopeID:      "k8s://prod-eks",
					GenerationID: "gen-2",
					Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
					Payload:      map[string]any{"cluster_id": "prod-eks"},
					EnqueuedAt:   t2,
					AvailableAt:  t2,
				})
				if err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				if len(writer.retractCalls) != 0 {
					t.Fatalf("scope %q: retractCalls = %d, want 0", scope, len(writer.retractCalls))
				}
				if !strings.Contains(res.EvidenceSummary, "reconciliation=suppressed_partial_warning") {
					t.Fatalf("scope %q: EvidenceSummary = %q, want reconciliation=suppressed_partial_warning", scope, res.EvidenceSummary)
				}
			})
		}
	})

	t.Run("partial_snapshot_empty_rows_never_retracts_even_with_safe_warnings", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
				kubernetesWarningEnvelope("w-safe", "prod-eks", "forbidden_resource", "crossplane_composites"),
			}},
			NodeWriter: writer,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-empty",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 0 {
			t.Fatalf("retractCalls = %d, want 0 for empty partial snapshot", len(writer.retractCalls))
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=not_requested") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=not_requested", res.EvidenceSummary)
		}
	})

	t.Run("partial_snapshot_malformed_warning_quarantines_and_suppresses_retract", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
				kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
				kubernetesWarningEnvelope("w-safe", "prod-eks", "forbidden_resource", "crossplane_composites"),
				{
					FactKind: cloud.KubernetesWarningFactKind,
					FactID:   "w-bad",
					Payload:  map[string]any{"cluster_id": "prod-eks"}, // missing required reason
				},
			}},
			NodeWriter: writer,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-bad-warning",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 0 {
			t.Fatalf("retractCalls = %d, want 0 when warning fact is quarantined", len(writer.retractCalls))
		}
		if !strings.Contains(res.EvidenceSummary, "1 input_invalid fact(s) quarantined") || !strings.Contains(res.EvidenceSummary, "reconciliation=suppressed_input_invalid") {
			t.Fatalf("EvidenceSummary = %q, want 1 quarantined and reconciliation=suppressed_input_invalid", res.EvidenceSummary)
		}
	})

	t.Run("partial_snapshot_rejects_mismatched_cluster_id", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
				kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
				kubernetesWarningEnvelope("w-safe", "prod-eks", "forbidden_resource", "crossplane_composites"),
			}},
			NodeWriter: writer,
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-bad-cluster",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "other-cluster"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		}); err == nil {
			t.Fatal("error = nil, want fail-closed error on partial cluster_id mismatch")
		}
		if writer.calls != 0 || len(writer.retractCalls) != 0 {
			t.Fatalf("writes=%d retracts=%d, want 0/0", writer.calls, len(writer.retractCalls))
		}
	})

	t.Run("partial_snapshot_with_canonical_gvr_non_workload_warnings_retracts", func(t *testing.T) {
		t.Parallel()
		pod := kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))
		pod.ObservedAt = t2
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &kindFilteringFactLoader{envelopes: []facts.Envelope{
				pod,
				kubernetesWarningEnvelope("w-rbac", "prod-eks", "forbidden_resource", "rbac.authorization.k8s.io/v1/clusterroles"),
				kubernetesWarningEnvelope("w-net", "prod-eks", "forbidden_resource", "networking.k8s.io/v1/ingresses"),
				kubernetesWarningEnvelope("w-core", "prod-eks", "forbidden_resource", "core/v1/nodes"),
				kubernetesWarningEnvelope("w-eso", "prod-eks", "forbidden_resource", "external-secrets.io/v1/externalsecrets"),
				kubernetesWarningEnvelope("w-gw", "prod-eks", "partial_list", "gateway.networking.k8s.io/v1/gateways"),
			}},
			NodeWriter: writer,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-gvr-safe",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 1 {
			t.Fatalf("retractCalls = %d, want 1 for canonical GVR non-workload warnings", len(writer.retractCalls))
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=applied_partial") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=applied_partial", res.EvidenceSummary)
		}
	})

	t.Run("partial_snapshot_blocks_retract_on_canonical_gvr_workload_malformed_or_unknown_group_warnings", func(t *testing.T) {
		t.Parallel()
		unsafeGVRs := []string{
			"apps/v1/deployments", // SDK v0.3.0 canonical warning payload token
			"apps/v1/replicasets",
			"apps/v1/statefulsets",
			"apps/v1/daemonsets",
			"core/v1/pods",
			"core/v1/namespaces",
			"batch/v1/jobs",
			"batch/v1/cronjobs",
			"custom.example.com/v1/services",
			"rbac.authorization.k8s.io//clusterroles",
			"/v1/nodes",
			"core/v1/",
			"rbac.authorization.k8s.io/v1",
			"rbac.authorization.k8s.io/v1/clusterroles/extra",
		}
		for _, scope := range unsafeGVRs {
			t.Run(scope, func(t *testing.T) {
				t.Parallel()
				writer := &recordingKubernetesWorkloadNodeWriter{}
				handler := KubernetesWorkloadMaterializationHandler{
					FactLoader: &kindFilteringFactLoader{envelopes: []facts.Envelope{
						kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
						kubernetesWarningEnvelope("w-safe", "prod-eks", "forbidden_resource", "rbac.authorization.k8s.io/v1/clusterroles"),
						kubernetesWarningEnvelope("w-unsafe", "prod-eks", "forbidden_resource", scope),
					}},
					NodeWriter: writer,
				}
				res, err := handler.Handle(context.Background(), reducercontract.Intent{
					IntentID:     "intent-partial-gvr-unsafe",
					ScopeID:      "k8s://prod-eks",
					GenerationID: "gen-2",
					Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
					Payload:      map[string]any{"cluster_id": "prod-eks"},
					EnqueuedAt:   t2,
					AvailableAt:  t2,
				})
				if err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				if len(writer.retractCalls) != 0 {
					t.Fatalf("gvr %q: retractCalls = %d, want 0", scope, len(writer.retractCalls))
				}
				if !strings.Contains(res.EvidenceSummary, "reconciliation=suppressed_partial_warning") {
					t.Fatalf("gvr %q: EvidenceSummary = %q, want reconciliation=suppressed_partial_warning", scope, res.EvidenceSummary)
				}
			})
		}
	})

	t.Run("partial_snapshot_blocks_retract_when_warning_cluster_id_mismatches", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			warnings []facts.Envelope
		}{
			{
				name: "foreign_safe_scope_only",
				warnings: []facts.Envelope{
					kubernetesWarningEnvelope("w-foreign", "other-cluster", "forbidden_resource", "crossplane_composites"),
				},
			},
			{
				name: "foreign_invalid_owner_reference",
				warnings: []facts.Envelope{
					kubernetesWarningEnvelope("w-foreign-owner", "other-cluster", "invalid_owner_reference", "functionrevision"),
				},
			},
			{
				name: "mixed_local_and_foreign_safe_warnings",
				warnings: []facts.Envelope{
					kubernetesWarningEnvelope("w-local", "prod-eks", "forbidden_resource", "crossplane_composites"),
					kubernetesWarningEnvelope("w-foreign", "other-cluster", "forbidden_resource", "clusterroles"),
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				writer := &recordingKubernetesWorkloadNodeWriter{}
				envelopes := append(
					[]facts.Envelope{kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))},
					tc.warnings...,
				)
				handler := KubernetesWorkloadMaterializationHandler{
					FactLoader: &kindFilteringFactLoader{envelopes: envelopes},
					NodeWriter: writer,
				}
				res, err := handler.Handle(context.Background(), reducercontract.Intent{
					IntentID:     "intent-partial-foreign-warning",
					ScopeID:      "k8s://prod-eks",
					GenerationID: "gen-2",
					Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
					Payload:      map[string]any{"cluster_id": "prod-eks"},
					EnqueuedAt:   t2,
					AvailableAt:  t2,
				})
				if err != nil {
					t.Fatalf("Handle() error = %v", err)
				}
				if len(writer.retractCalls) != 0 {
					t.Fatalf("%s: retractCalls = %d, want 0 for foreign-cluster warning", tc.name, len(writer.retractCalls))
				}
				if !strings.Contains(res.EvidenceSummary, "reconciliation=suppressed_partial_warning") {
					t.Fatalf("%s: EvidenceSummary = %q, want reconciliation=suppressed_partial_warning", tc.name, res.EvidenceSummary)
				}
			})
		}
	})

	t.Run("can_retract_partial_workloads_rejects_empty_warnings", func(t *testing.T) {
		t.Parallel()
		if canRetractPartialWorkloads("prod-eks", nil) || canRetractPartialWorkloads("prod-eks", []workloadCollectionWarning{}) {
			t.Fatal("canRetractPartialWorkloads(empty) = true, want false")
		}
	})
}
