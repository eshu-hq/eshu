// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// TestOwnedPodCRIDigestConflictingPodsStaysAmbiguous proves that when two owned
// Pods resolve the same declared tag to different content digests, the
// controller stays ambiguous with CandidateSourceDigests populated, explicit
// NonPromotion set, and zero controller RUNS_IMAGE edges.
func TestOwnedPodCRIDigestConflictingPodsStaysAmbiguous(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedA := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	resolvedB := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest2
	descB := "oci-descriptor://" + testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest2

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedA}, false),
		testWorkloadPodTemplateFact("pod-2", "core/v1/pods", "checkout-pod-2", "uid-p2", []string{imageRef}, map[string]string{imageRef: resolvedB}, false),
		testWorkloadRelFact("rel-p1-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-p2-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-2", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
		k8sSourceManifestWithNode("oci-2", testK8sRegistry, testK8sRepository, testK8sDigest2, descB, false),
	}

	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")
	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
	assertKubernetesOutcome(t, decision, KubernetesCorrelationAmbiguous, driftUnknown)
	if !decision.ProvenanceOnly {
		t.Fatal("conflicting propagated digests ProvenanceOnly = false, want true")
	}
	if decision.NonPromotion == "" {
		t.Fatal("conflicting propagated digests NonPromotion = empty, want explicit non-promotion")
	}
	wantCandidates := []string{testK8sDigest, testK8sDigest2}
	if !slices.Equal(decision.CandidateSourceDigests, wantCandidates) {
		t.Fatalf("candidate_source_digests = %v, want %v", decision.CandidateSourceDigests, wantCandidates)
	}

	rows, tally, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	for _, row := range rows {
		if payloadcore.AnyToString(row["workload_uid"]) == deployID {
			t.Fatalf("unexpected RUNS_IMAGE edge materialized for conflicting controller: %+v", row)
		}
	}
	if tally.materialized["owned_pod_cri_digest"] != 0 {
		t.Fatalf("tally.materialized[owned_pod_cri_digest] = %d, want 0", tally.materialized["owned_pod_cri_digest"])
	}
}

// TestOwnedPodCRIDigestRestraints proves negative/restraint cases:
//   - 0 owned Pods stays derived / 0 edges
//   - unresolved OCI source stays unresolved (no tag fallback) / 0 edges
//   - tombstoned OCI source stays stale / 0 edges
//   - selector_match never propagates
//   - tombstoned owner_reference never propagates and emits no identity decision
func TestOwnedPodCRIDigestRestraints(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")

	cases := []struct {
		name        string
		envelopes   []facts.Envelope
		wantOutcome KubernetesCorrelationOutcome
		wantDrift   string
	}{
		{
			name: "zero owned pods stays derived",
			envelopes: []facts.Envelope{
				testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
				k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest, "", false),
			},
			wantOutcome: KubernetesCorrelationDerived,
			wantDrift:   driftInSync,
		},
		{
			name: "unresolved OCI source does not fall through to tag",
			envelopes: []facts.Envelope{
				testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				testWorkloadRelFact("rel-p1-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
				k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest2, "", false),
			},
			wantOutcome: KubernetesCorrelationUnresolved,
			wantDrift:   driftMissingSource,
		},
		{
			name: "tombstoned OCI source stays stale",
			envelopes: []facts.Envelope{
				testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				testWorkloadRelFact("rel-p1-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
				k8sSourceManifestWithNode("oci-dead", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), true),
			},
			wantOutcome: KubernetesCorrelationStale,
			wantDrift:   driftStaleSource,
		},
		{
			name: "selector_match never propagates CRI digest",
			envelopes: []facts.Envelope{
				testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				testWorkloadRelFact("rel-sel", relKubernetesSelectorMatch, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
				k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
				k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest, "", false),
			},
			wantOutcome: KubernetesCorrelationDerived,
			wantDrift:   driftInSync,
		},
		{
			name: "tombstoned owner_reference never propagates",
			envelopes: []facts.Envelope{
				testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				testWorkloadRelFact("rel-dead", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", true),
				k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
				k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest, "", false),
			},
			wantOutcome: KubernetesCorrelationDerived,
			wantDrift:   driftInSync,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			decisions := BuildKubernetesCorrelationDecisions(tc.envelopes)
			decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
			assertKubernetesOutcome(t, decision, tc.wantOutcome, tc.wantDrift)
			if !decision.ProvenanceOnly {
				t.Fatalf("ProvenanceOnly = false, want true for outcome %q", tc.wantOutcome)
			}

			rows, _, _, err := ExtractKubernetesCorrelationEdgeRows(tc.envelopes)
			if err != nil {
				t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
			}
			for _, row := range rows {
				if payloadcore.AnyToString(row["workload_uid"]) == deployID {
					t.Fatalf("unexpected RUNS_IMAGE edge materialized for controller: %+v", row)
				}
			}
		})
	}
}

// TestOwnedPodCRIDigestTombstonedRelationshipSkippedInIndex proves
// ingestRelationship skips tombstoned relationship envelopes so they emit no
// identity decision either.
func TestOwnedPodCRIDigestTombstonedRelationshipSkippedInIndex(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testWorkloadRelFact("rel-dead", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", true),
	}
	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	if len(decisions) != 0 {
		t.Fatalf("decisions = %+v, want 0 for tombstoned relationship", decisions)
	}
}

// TestOwnedPodCRIDigestCyclicOwnerReferenceTerminatesSafely proves self-loops
// and multi-hop cycles in owner_reference edges terminate safely without
// infinite loops while still propagating to reachable owners.
func TestOwnedPodCRIDigestCyclicOwnerReferenceTerminatesSafely(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
		testWorkloadRelFact("rel-self", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "core/v1/pods", "checkout-pod-1", false),
		testWorkloadRelFact("rel-p-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
		testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
		testWorkloadRelFact("rel-d-p", relKubernetesOwnerReference, "apps/v1/deployments", "checkout", "core/v1/pods", "checkout-pod-1", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
	}

	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
	assertKubernetesOutcome(t, decision, KubernetesCorrelationExact, driftInSync)
	if decision.JoinMode != "owned_pod_cri_digest" {
		t.Fatalf("join_mode = %q, want owned_pod_cri_digest", decision.JoinMode)
	}
}

// TestOwnedPodCRIDigestWebhookSidecarNotEmittedOnController proves a
// webhook-injected sidecar present only on an owned Pod is NOT emitted on the
// owning Deployment when the Deployment does not declare that image ref.
func TestOwnedPodCRIDigestWebhookSidecarNotEmittedOnController(t *testing.T) {
	t.Parallel()

	appRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	appResolved := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	sidecarRepo := "mesh/envoy-proxy"
	sidecarRef := testK8sRegistry + "/" + sidecarRepo + ":v9.0.0"
	sidecarResolved := testK8sRegistry + "/" + sidecarRepo + "@" + testK8sDigest2
	sidecarDesc := "oci-descriptor://" + testK8sRegistry + "/" + sidecarRepo + "@" + testK8sDigest2

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{appRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{appRef, sidecarRef}, map[string]string{
			appRef:     appResolved,
			sidecarRef: sidecarResolved,
		}, false),
		testWorkloadRelFact("rel-p-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-app", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
		k8sSourceManifestWithNode("oci-sidecar", testK8sRegistry, sidecarRepo, testK8sDigest2, sidecarDesc, false),
	}

	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")
	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	byKey := kubernetesCorrelationByImageRef(decisions)
	if _, exists := byKey[deployID+"|"+sidecarRef+"|"]; exists {
		t.Fatalf("webhook-injected sidecar %q must NOT be emitted on Deployment", sidecarRef)
	}

	rows, _, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	deployEdges := 0
	for _, row := range rows {
		if payloadcore.AnyToString(row["workload_uid"]) == deployID {
			deployEdges++
			if got := payloadcore.AnyToString(row["source_uid"]); got != testCheckoutDescriptorID() {
				t.Fatalf("Deployment edge source_uid = %q, want %q (never sidecar)", got, testCheckoutDescriptorID())
			}
		}
	}
	if deployEdges != 1 {
		t.Fatalf("Deployment RUNS_IMAGE edges = %d, want 1", deployEdges)
	}
}

// TestOwnedPodCRIDigestDirectDigestPrecedenceAndSkippedTally proves:
//   - a Deployment declaring a digest ref directly retains resolution_mode="digest"
//     even when an owned Pod also carries a CRI digest, and
//   - a propagated exact decision whose OCI digest has no canonical node skips
//     under tally.skipped["owned_pod_cri_digest"].
func TestOwnedPodCRIDigestDirectDigestPrecedenceAndSkippedTally(t *testing.T) {
	t.Parallel()

	digestRef := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	tagRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest

	// Case 1: direct digest ref on controller retains "digest".
	directEnvelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{digestRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{digestRef}, map[string]string{digestRef: resolvedDigest}, false),
		testWorkloadRelFact("rel-p-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
	}
	rows, tally, _, err := ExtractKubernetesCorrelationEdgeRows(directEnvelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if tally.materialized[joinModeDigest] != 2 || tally.materialized["owned_pod_cri_digest"] != 0 {
		t.Fatalf("tally.materialized = %+v, want digest=2 owned_pod_cri_digest=0", tally.materialized)
	}

	// Case 2: propagated exact decision with tag-only source (no canonical node) skips under owned_pod_cri_digest.
	skipEnvelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{tagRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{tagRef}, map[string]string{tagRef: resolvedDigest}, false),
		testWorkloadRelFact("rel-p-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
		k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest, "", false),
	}
	skipRows, skipTally, _, err := ExtractKubernetesCorrelationEdgeRows(skipEnvelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	if len(skipRows) != 0 {
		t.Fatalf("rows = %d, want 0 when no canonical OCI node exists", len(skipRows))
	}
	if skipTally.skipped["owned_pod_cri_digest"] != 1 {
		t.Fatalf("skipped[owned_pod_cri_digest] = %d, want 1", skipTally.skipped["owned_pod_cri_digest"])
	}
	if skipTally.skipped[joinModeDigest] != 1 {
		t.Fatalf("skipped[digest] = %d, want 1", skipTally.skipped[joinModeDigest])
	}
}
