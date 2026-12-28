// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func testWorkloadObjectID(gvr, name string) string {
	return "k8s://" + testK8sCluster + "/" + gvr + "/" + testK8sNamespace + "/" + name
}

func testWorkloadPodTemplateFact(
	factID, gvr, name, uid string,
	imageRefs []string,
	resolved map[string]string,
	tombstone bool,
) facts.Envelope {
	objectID := testWorkloadObjectID(gvr, name)
	containers := make([]any, 0, len(imageRefs))
	for i, ref := range imageRefs {
		container := map[string]any{
			"name":  name + "-c" + string(rune('0'+i)),
			"image": ref,
			"init":  false,
		}
		if d, ok := resolved[ref]; ok && d != "" {
			container["resolved_image_digest"] = d
		}
		containers = append(containers, container)
	}
	return facts.Envelope{
		FactID:      factID,
		FactKind:    cloud.KubernetesPodTemplateFactKind,
		IsTombstone: tombstone,
		Payload: map[string]any{
			"cluster_id":             testK8sCluster,
			"object_id":              objectID,
			"group_version_resource": gvr,
			"namespace":              testK8sNamespace,
			"name":                   name,
			"uid":                    uid,
			"service_account":        "default",
			"image_refs":             imageRefs,
			"containers":             containers,
			"selector":               map[string]any{"app": name},
			"labels":                 map[string]any{"app": name},
			"correlation_anchors":    append([]string{objectID}, imageRefs...),
		},
	}
}

func testWorkloadRelFact(
	factID, relType, fromGVR, fromName, toGVR, toName string,
	tombstone bool,
) facts.Envelope {
	from := testWorkloadObjectID(fromGVR, fromName)
	to := testWorkloadObjectID(toGVR, toName)
	return facts.Envelope{
		FactID:      factID,
		FactKind:    cloud.KubernetesRelationshipFactKind,
		IsTombstone: tombstone,
		Payload: map[string]any{
			"cluster_id":                  testK8sCluster,
			"relationship_type":           relType,
			"from_object_id":              from,
			"to_object_id":                to,
			"from_group_version_resource": fromGVR,
			"to_group_version_resource":   toGVR,
			"correlation_anchors":         []string{from, to},
		},
	}
}

func newK8sEdgeTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("k8s-corr-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

func k8sEdgeCounterValue(t *testing.T, reader *sdkmetric.ManualReader, resolutionMode string) int64 {
	t.Helper()
	var resources metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resources); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, scope := range resources.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_kubernetes_correlation_edges_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value("resolution_mode"); exists && val.AsString() == resolutionMode {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// TestOwnedPodCRIDigestPropagatesAcrossControllerChains proves exact upward
// CRI-digest propagation across Deployment (via ReplicaSet with no pod_template),
// StatefulSet, DaemonSet, and CronJob (via Job with no pod_template).
func TestOwnedPodCRIDigestPropagatesAcrossControllerChains(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	descriptorID := testCheckoutDescriptorID()

	cases := []struct {
		name           string
		controllerGVR  string
		controllerName string
		rels           []facts.Envelope
		wantEdges      []string
	}{
		{
			name:           "Pod -> ReplicaSet -> Deployment (intermediate RS only in owner_reference)",
			controllerGVR:  "apps/v1/deployments",
			controllerName: "checkout",
			rels: []facts.Envelope{
				testWorkloadRelFact("rel-pod-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs-1", false),
				testWorkloadRelFact("rel-rs-deploy", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs-1", "apps/v1/deployments", "checkout", false),
			},
			wantEdges: []string{"rel-pod-rs", "rel-rs-deploy"},
		},
		{
			name:           "Pod -> StatefulSet",
			controllerGVR:  "apps/v1/statefulsets",
			controllerName: "ledger",
			rels: []facts.Envelope{
				testWorkloadRelFact("rel-pod-sts", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/statefulsets", "ledger", false),
			},
			wantEdges: []string{"rel-pod-sts"},
		},
		{
			name:           "Pod -> DaemonSet",
			controllerGVR:  "apps/v1/daemonsets",
			controllerName: "node-agent",
			rels: []facts.Envelope{
				testWorkloadRelFact("rel-pod-ds", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/daemonsets", "node-agent", false),
			},
			wantEdges: []string{"rel-pod-ds"},
		},
		{
			name:           "Pod -> Job -> CronJob (intermediate Job only in owner_reference)",
			controllerGVR:  "batch/v1/cronjobs",
			controllerName: "nightly-billing",
			rels: []facts.Envelope{
				testWorkloadRelFact("rel-pod-job", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "batch/v1/jobs", "nightly-billing-1", false),
				testWorkloadRelFact("rel-job-cj", relKubernetesOwnerReference, "batch/v1/jobs", "nightly-billing-1", "batch/v1/cronjobs", "nightly-billing", false),
			},
			wantEdges: []string{"rel-pod-job", "rel-job-cj"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testWorkloadPodTemplateFact("ctrl-1", tc.controllerGVR, tc.controllerName, "uid-ctrl", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-pod", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, descriptorID, false),
			}
			envelopes = append(envelopes, tc.rels...)

			controllerID := testWorkloadObjectID(tc.controllerGVR, tc.controllerName)
			podID := testWorkloadObjectID("core/v1/pods", "checkout-pod-1")

			decisions := BuildKubernetesCorrelationDecisions(envelopes)
			byKey := kubernetesCorrelationByImageRef(decisions)

			ctrlDecision, ok := byKey[controllerID+"|"+imageRef+"|"]
			if !ok {
				t.Fatalf("missing controller decision for %s", controllerID)
			}
			assertKubernetesOutcome(t, ctrlDecision, KubernetesCorrelationExact, driftInSync)
			if ctrlDecision.ProvenanceOnly {
				t.Fatal("controller decision ProvenanceOnly = true, want false")
			}
			if ctrlDecision.JoinMode != "owned_pod_cri_digest" {
				t.Fatalf("controller join_mode = %q, want owned_pod_cri_digest", ctrlDecision.JoinMode)
			}
			if ctrlDecision.SourceDigest != testK8sDigest {
				t.Fatalf("controller source_digest = %q, want %q", ctrlDecision.SourceDigest, testK8sDigest)
			}
			for _, wantFact := range append([]string{"ctrl-1", "pod-1", "oci-1"}, tc.wantEdges...) {
				if !slices.Contains(ctrlDecision.EvidenceFactIDs, wantFact) {
					t.Fatalf("controller evidence_fact_ids = %v, missing %q", ctrlDecision.EvidenceFactIDs, wantFact)
				}
			}

			podDecision := byKey[podID+"|"+imageRef+"|"]
			assertKubernetesOutcome(t, podDecision, KubernetesCorrelationExact, driftInSync)
			if podDecision.JoinMode != joinModeDigest {
				t.Fatalf("pod join_mode = %q, want %q", podDecision.JoinMode, joinModeDigest)
			}

			rows, tally, quarantined, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
			if err != nil {
				t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
			}
			if len(quarantined) != 0 {
				t.Fatalf("quarantined = %d, want 0", len(quarantined))
			}
			if len(rows) != 2 {
				t.Fatalf("rows = %d, want 2 (controller + pod)", len(rows))
			}
			if tally.materialized["owned_pod_cri_digest"] != 1 {
				t.Fatalf("tally.materialized[owned_pod_cri_digest] = %d, want 1", tally.materialized["owned_pod_cri_digest"])
			}
			if tally.materialized[joinModeDigest] != 1 {
				t.Fatalf("tally.materialized[digest] = %d, want 1", tally.materialized[joinModeDigest])
			}

			rowByWorkload := map[string]map[string]any{}
			for _, row := range rows {
				rowByWorkload[payloadcore.AnyToString(row["workload_uid"])] = row
			}
			if got := payloadcore.AnyToString(rowByWorkload[controllerID]["resolution_mode"]); got != "owned_pod_cri_digest" {
				t.Fatalf("controller row resolution_mode = %q, want owned_pod_cri_digest", got)
			}
			if got := payloadcore.AnyToString(rowByWorkload[podID]["resolution_mode"]); got != joinModeDigest {
				t.Fatalf("pod row resolution_mode = %q, want %q", got, joinModeDigest)
			}
		})
	}
}

// TestOwnedPodCRIDigestMirrorSpellingAgreementPromotesExact proves two owned
// Pods resolving the same declared tag to the same content digest via different
// registry/mirror spellings agree and promote the controller to exact
// owned_pod_cri_digest.
func TestOwnedPodCRIDigestMirrorSpellingAgreementPromotesExact(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	viaRegistry := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	viaMirror := "mirror.example.net/" + testK8sRepository + "@" + testK8sDigest

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: viaRegistry}, false),
		testWorkloadPodTemplateFact("pod-2", "core/v1/pods", "checkout-pod-2", "uid-p2", []string{imageRef}, map[string]string{imageRef: viaMirror}, false),
		testWorkloadRelFact("rel-p1-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-p2-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-2", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
	}

	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")
	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
	assertKubernetesOutcome(t, decision, KubernetesCorrelationExact, driftInSync)
	if decision.JoinMode != "owned_pod_cri_digest" {
		t.Fatalf("join_mode = %q, want owned_pod_cri_digest", decision.JoinMode)
	}
	if decision.SourceDigest != testK8sDigest {
		t.Fatalf("source_digest = %q, want %q", decision.SourceDigest, testK8sDigest)
	}
	if len(decision.CandidateSourceDigests) != 0 {
		t.Fatalf("candidate_source_digests = %v, want empty for agreeing mirror digests", decision.CandidateSourceDigests)
	}
	for _, wantFact := range []string{"deploy-1", "pod-1", "pod-2", "rel-p1-rs", "rel-p2-rs", "rel-rs-d", "oci-1"} {
		if !slices.Contains(decision.EvidenceFactIDs, wantFact) {
			t.Fatalf("evidence_fact_ids = %v, missing %q", decision.EvidenceFactIDs, wantFact)
		}
	}
}

// TestOwnedPodCRIDigestMaterializationIdempotencyAndTelemetry proves repeated
// materialization runs produce identical rows and emit the counter
// eshu_dp_kubernetes_correlation_edges_total{resolution_mode="owned_pod_cri_digest"}.
func TestOwnedPodCRIDigestMaterializationIdempotencyAndTelemetry(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
		testWorkloadRelFact("rel-p1-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
	}

	instruments, reader := newK8sEdgeTestInstruments(t)
	loader := &stubKubernetesCorrelationFactLoader{scopeFacts: envelopes}

	firstWriter := &recordingKubernetesCorrelationEdgeWriter{}
	handler := KubernetesCorrelationMaterializationHandler{
		FactLoader:           loader,
		EdgeWriter:           firstWriter,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		Instruments:          instruments,
	}
	if _, err := handler.Handle(context.Background(), kubernetesCorrelationMaterializationIntent()); err != nil {
		t.Fatalf("first Handle error: %v", err)
	}

	secondWriter := &recordingKubernetesCorrelationEdgeWriter{}
	handler.EdgeWriter = secondWriter
	if _, err := handler.Handle(context.Background(), kubernetesCorrelationMaterializationIntent()); err != nil {
		t.Fatalf("second Handle error: %v", err)
	}

	if len(firstWriter.writtenRows) != 2 || len(secondWriter.writtenRows) != 2 {
		t.Fatalf("rows first=%d second=%d, want 2 and 2", len(firstWriter.writtenRows), len(secondWriter.writtenRows))
	}
	for i := range firstWriter.writtenRows {
		for _, field := range []string{"workload_uid", "source_uid", "resolution_mode", "image_ref", "source_digest"} {
			if payloadcore.AnyToString(firstWriter.writtenRows[i][field]) != payloadcore.AnyToString(secondWriter.writtenRows[i][field]) {
				t.Fatalf("row %d field %q differed across runs: %v vs %v", i, field, firstWriter.writtenRows[i][field], secondWriter.writtenRows[i][field])
			}
		}
	}

	if got := k8sEdgeCounterValue(t, reader, "owned_pod_cri_digest"); got != 2 {
		t.Fatalf("eshu_dp_kubernetes_correlation_edges_total{resolution_mode=owned_pod_cri_digest} = %d, want 2 (1 per run)", got)
	}
	if got := k8sEdgeCounterValue(t, reader, joinModeDigest); got != 2 {
		t.Fatalf("eshu_dp_kubernetes_correlation_edges_total{resolution_mode=digest} = %d, want 2 (1 per run)", got)
	}
}
