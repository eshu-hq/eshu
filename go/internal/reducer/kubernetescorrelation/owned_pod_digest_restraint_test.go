// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"fmt"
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

// TestOwnedPodCRIDigestUpgradeToDirectDigestOnSameWorkload proves that when a
// single controller declares both a tag ref (resolved via owned_pod_cri_digest)
// and a direct digest ref resolving to the same OCI source node, and the tag
// ref sorts before the digest ref, ExtractKubernetesCorrelationEdgeRows upgrades
// the existing row in place to resolution_mode="digest", rewrites image_ref to
// the digest ref, and removes the superseded owned_pod_cri_digest entry from
// tally.materialized.
func TestOwnedPodCRIDigestUpgradeToDirectDigestOnSameWorkload(t *testing.T) {
	t.Parallel()

	tagRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	digestRef := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	if tagRef >= digestRef {
		t.Fatalf("precondition failed: tagRef %q must sort before digestRef %q so upgrade branch runs", tagRef, digestRef)
	}

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{tagRef, digestRef}, nil, false),
		testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{tagRef}, map[string]string{tagRef: digestRef}, false),
		testWorkloadRelFact("rel-p-d", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
	}

	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")
	podID := testWorkloadObjectID("core/v1/pods", "checkout-pod-1")

	// Confirm the classifier actually produces the tag decision (owned_pod_cri_digest)
	// before the direct digest decision for the same controller.
	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	var deployDecisions []KubernetesCorrelationDecision
	for _, d := range decisions {
		if d.WorkloadObjectID == deployID && d.IdentityEdgeKey == "" {
			deployDecisions = append(deployDecisions, d)
		}
	}
	if len(deployDecisions) != 2 {
		t.Fatalf("deploy image decisions = %d, want 2", len(deployDecisions))
	}
	if deployDecisions[0].ImageRef != tagRef || deployDecisions[0].JoinMode != joinModeOwnedPodCRIDigest {
		t.Fatalf("first deploy decision = (%q, %q), want (%q, %q)", deployDecisions[0].ImageRef, deployDecisions[0].JoinMode, tagRef, joinModeOwnedPodCRIDigest)
	}
	if deployDecisions[1].ImageRef != digestRef || deployDecisions[1].JoinMode != joinModeDigest {
		t.Fatalf("second deploy decision = (%q, %q), want (%q, %q)", deployDecisions[1].ImageRef, deployDecisions[1].JoinMode, digestRef, joinModeDigest)
	}

	rows, tally, quarantined, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0", len(quarantined))
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (1 deduplicated controller edge + 1 owned pod edge)", len(rows))
	}

	var deployRows []map[string]any
	var podRows []map[string]any
	for _, row := range rows {
		switch payloadcore.AnyToString(row["workload_uid"]) {
		case deployID:
			deployRows = append(deployRows, row)
		case podID:
			podRows = append(podRows, row)
		}
	}
	if len(deployRows) != 1 {
		t.Fatalf("deploy RUNS_IMAGE rows = %d, want 1", len(deployRows))
	}
	if got := payloadcore.AnyToString(deployRows[0]["resolution_mode"]); got != joinModeDigest {
		t.Fatalf("deploy row resolution_mode = %q, want %q", got, joinModeDigest)
	}
	if got := payloadcore.AnyToString(deployRows[0]["image_ref"]); got != digestRef {
		t.Fatalf("deploy row image_ref = %q, want %q", got, digestRef)
	}
	if got := payloadcore.AnyToString(deployRows[0]["source_uid"]); got != testCheckoutDescriptorID() {
		t.Fatalf("deploy row source_uid = %q, want %q", got, testCheckoutDescriptorID())
	}
	if len(podRows) != 1 {
		t.Fatalf("pod RUNS_IMAGE rows = %d, want 1", len(podRows))
	}

	if _, hasPropagated := tally.materialized[joinModeOwnedPodCRIDigest]; hasPropagated {
		t.Fatalf("tally.materialized = %+v, must not retain %q key after upgrade", tally.materialized, joinModeOwnedPodCRIDigest)
	}
	if len(tally.materialized) != 1 || tally.materialized[joinModeDigest] != 2 {
		t.Fatalf("tally.materialized = %+v, want only {%q: 2}", tally.materialized, joinModeDigest)
	}
}

// TestOwnedPodCRIDigestPromotableCRIRefPrefersActiveOverTombstonedMirror proves
// promotableCRIRef skips a lexicographically-first tombstoned mirror spelling
// when another mirror spelling of the same sha256 digest is active in the OCI
// source index, promoting to exact (owned_pod_cri_digest, driftInSync) rather
// than stale — while still returning stale when no active mirror exists.
func TestOwnedPodCRIDigestPromotableCRIRefPrefersActiveOverTombstonedMirror(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	tombstonedMirrorRegistry := "a-mirror.example.net"
	tombstonedMirrorRef := tombstonedMirrorRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	tombstonedMirrorDesc := "oci-descriptor://" + tombstonedMirrorRef
	activeRef := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
	if tombstonedMirrorRef >= activeRef {
		t.Fatalf("precondition failed: tombstoned mirror %q must sort before active ref %q", tombstonedMirrorRef, activeRef)
	}

	deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")

	t.Run("active second mirror wins over tombstoned first mirror", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
			testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: tombstonedMirrorRef}, false),
			testWorkloadPodTemplateFact("pod-2", "core/v1/pods", "checkout-pod-2", "uid-p2", []string{imageRef}, map[string]string{imageRef: activeRef}, false),
			testWorkloadRelFact("rel-p1-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
			testWorkloadRelFact("rel-p2-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-2", "apps/v1/replicasets", "checkout-rs", false),
			testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
			k8sSourceManifestWithNode("oci-tombstoned", tombstonedMirrorRegistry, testK8sRepository, testK8sDigest, tombstonedMirrorDesc, true),
			k8sSourceManifestWithNode("oci-active", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
		}

		decisions := BuildKubernetesCorrelationDecisions(envelopes)
		decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
		assertKubernetesOutcome(t, decision, KubernetesCorrelationExact, driftInSync)
		if decision.JoinMode != joinModeOwnedPodCRIDigest {
			t.Fatalf("join_mode = %q, want %q", decision.JoinMode, joinModeOwnedPodCRIDigest)
		}
		if decision.ProvenanceOnly {
			t.Fatal("ProvenanceOnly = true, want false")
		}
		if decision.SourceDigest != testK8sDigest {
			t.Fatalf("source_digest = %q, want %q", decision.SourceDigest, testK8sDigest)
		}
		if decision.Reason != "owned-pod CRI-resolved digest matches an active deployment-source digest" {
			t.Fatalf("reason = %q, want owned-pod CRI-resolved digest reason", decision.Reason)
		}

		rows, _, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
		}
		foundDeploy := false
		for _, row := range rows {
			if payloadcore.AnyToString(row["workload_uid"]) == deployID {
				foundDeploy = true
				if got := payloadcore.AnyToString(row["resolution_mode"]); got != joinModeOwnedPodCRIDigest {
					t.Fatalf("deploy row resolution_mode = %q, want %q", got, joinModeOwnedPodCRIDigest)
				}
				if got := payloadcore.AnyToString(row["source_uid"]); got != testCheckoutDescriptorID() {
					t.Fatalf("deploy row source_uid = %q, want %q", got, testCheckoutDescriptorID())
				}
			}
		}
		if !foundDeploy {
			t.Fatal("missing RUNS_IMAGE edge for deployment with active second mirror")
		}
	})

	t.Run("tombstoned mirror falls back to stale when no active mirror resolves", func(t *testing.T) {
		t.Parallel()

		envelopes := []facts.Envelope{
			testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
			testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: tombstonedMirrorRef}, false),
			testWorkloadPodTemplateFact("pod-2", "core/v1/pods", "checkout-pod-2", "uid-p2", []string{imageRef}, map[string]string{imageRef: activeRef}, false),
			testWorkloadRelFact("rel-p1-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/replicasets", "checkout-rs", false),
			testWorkloadRelFact("rel-p2-rs", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-2", "apps/v1/replicasets", "checkout-rs", false),
			testWorkloadRelFact("rel-rs-d", relKubernetesOwnerReference, "apps/v1/replicasets", "checkout-rs", "apps/v1/deployments", "checkout", false),
			k8sSourceManifestWithNode("oci-tombstoned", tombstonedMirrorRegistry, testK8sRepository, testK8sDigest, tombstonedMirrorDesc, true),
		}

		decisions := BuildKubernetesCorrelationDecisions(envelopes)
		decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
		assertKubernetesOutcome(t, decision, KubernetesCorrelationStale, driftStaleSource)
		if !decision.ProvenanceOnly {
			t.Fatal("ProvenanceOnly = false, want true for stale mirror")
		}
	})
}

// TestOwnedPodCRIDigestMaxPropagationDepthBound proves upward propagation over
// structural owner_reference edges reaches hop maxOwnedPodPropagationDepth (8)
// and stops before hop 9 so w8 resolves exact (owned_pod_cri_digest) while w9
// stays non-exact with zero RUNS_IMAGE edges.
func TestOwnedPodCRIDigestMaxPropagationDepthBound(t *testing.T) {
	t.Parallel()

	if maxOwnedPodPropagationDepth != 8 {
		t.Fatalf("maxOwnedPodPropagationDepth = %d, want 8", maxOwnedPodPropagationDepth)
	}

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest

	envelopes := []facts.Envelope{
		testWorkloadPodTemplateFact("pod-0", "core/v1/pods", "chain-pod", "uid-p0", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
		k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
		k8sSourceTagFact("tag-1", testK8sRegistry, testK8sRepository, "v1.2.3", testK8sDigest, "", false),
	}

	const chainGVR = "apps/v1/deployments"
	prevGVR := "core/v1/pods"
	prevName := "chain-pod"
	for hop := 1; hop <= maxOwnedPodPropagationDepth+1; hop++ {
		name := fmt.Sprintf("w%d", hop)
		envelopes = append(
			envelopes,
			testWorkloadPodTemplateFact(fmt.Sprintf("ctrl-%d", hop), chainGVR, name, fmt.Sprintf("uid-w%d", hop), []string{imageRef}, nil, false),
			testWorkloadRelFact(fmt.Sprintf("rel-%d", hop), relKubernetesOwnerReference, prevGVR, prevName, chainGVR, name, false),
		)
		prevGVR = chainGVR
		prevName = name
	}

	w8ID := testWorkloadObjectID(chainGVR, "w8")
	w9ID := testWorkloadObjectID(chainGVR, "w9")

	decisions := BuildKubernetesCorrelationDecisions(envelopes)
	byKey := kubernetesCorrelationByImageRef(decisions)

	w8Decision := byKey[w8ID+"|"+imageRef+"|"]
	assertKubernetesOutcome(t, w8Decision, KubernetesCorrelationExact, driftInSync)
	if w8Decision.JoinMode != joinModeOwnedPodCRIDigest {
		t.Fatalf("w8 join_mode = %q, want %q", w8Decision.JoinMode, joinModeOwnedPodCRIDigest)
	}
	if w8Decision.ProvenanceOnly {
		t.Fatal("w8 ProvenanceOnly = true, want false")
	}

	w9Decision := byKey[w9ID+"|"+imageRef+"|"]
	assertKubernetesOutcome(t, w9Decision, KubernetesCorrelationDerived, driftInSync)
	if w9Decision.JoinMode != joinModeTag {
		t.Fatalf("w9 join_mode = %q, want %q", w9Decision.JoinMode, joinModeTag)
	}
	if !w9Decision.ProvenanceOnly {
		t.Fatal("w9 ProvenanceOnly = false, want true")
	}

	rows, tally, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
	}
	if len(rows) != maxOwnedPodPropagationDepth+1 {
		t.Fatalf("rows = %d, want %d (pod + w1..w8)", len(rows), maxOwnedPodPropagationDepth+1)
	}
	if tally.materialized[joinModeDigest] != 1 {
		t.Fatalf("tally.materialized[%q] = %d, want 1", joinModeDigest, tally.materialized[joinModeDigest])
	}
	if tally.materialized[joinModeOwnedPodCRIDigest] != maxOwnedPodPropagationDepth {
		t.Fatalf("tally.materialized[%q] = %d, want %d", joinModeOwnedPodCRIDigest, tally.materialized[joinModeOwnedPodCRIDigest], maxOwnedPodPropagationDepth)
	}

	foundW8 := false
	for _, row := range rows {
		uid := payloadcore.AnyToString(row["workload_uid"])
		if uid == w8ID {
			foundW8 = true
			if got := payloadcore.AnyToString(row["resolution_mode"]); got != joinModeOwnedPodCRIDigest {
				t.Fatalf("w8 row resolution_mode = %q, want %q", got, joinModeOwnedPodCRIDigest)
			}
		}
		if uid == w9ID {
			t.Fatalf("unexpected RUNS_IMAGE edge materialized beyond maxOwnedPodPropagationDepth for w9: %+v", row)
		}
	}
	if !foundW8 {
		t.Fatal("missing RUNS_IMAGE edge for w8 at maxOwnedPodPropagationDepth")
	}
}

// TestOwnedPodCRIDigestMutationGuards pins edge-case contracts on resolution
// mode screening, duplicate direct-digest tallying, multi-tombstoned mirror
// precedence, and deterministic identity-edge sorting.
func TestOwnedPodCRIDigestMutationGuards(t *testing.T) {
	t.Parallel()

	t.Run("rejects unknown resolution mode", func(t *testing.T) {
		t.Parallel()
		if mode, ok := kubernetesCorrelationEdgeResolutionMode(joinModeTag); ok || mode != "" {
			t.Fatalf("kubernetesCorrelationEdgeResolutionMode(%q) = (%q, %v), want (\"\", false)", joinModeTag, mode, ok)
		}
		if mode, ok := kubernetesCorrelationEdgeResolutionMode("unexpected"); ok || mode != "" {
			t.Fatalf("kubernetesCorrelationEdgeResolutionMode(\"unexpected\") = (%q, %v), want (\"\", false)", mode, ok)
		}
	})

	t.Run("duplicate direct digest refs on one workload keep tally exact", func(t *testing.T) {
		t.Parallel()
		// A Pod declaring both a tag ref (resolved directly via CRI) and an explicit
		// digest ref for the same OCI manifest yields two joinModeDigest decisions
		// targeting the same (workload, source) edge. The duplicate must keep the
		// existing digest row and tally unchanged (no spurious decrement of
		// owned_pod_cri_digest or double-count of digest).
		tagRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
		digestRef := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest
		envelopes := []facts.Envelope{
			testWorkloadPodTemplateFact("pod-dup", "core/v1/pods", "checkout-dup", "uid-dup",
				[]string{tagRef, digestRef}, map[string]string{tagRef: digestRef}, false),
			k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
		}
		rows, tally, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows = %d, want 1", len(rows))
		}
		if len(tally.materialized) != 1 || tally.materialized[joinModeDigest] != 1 {
			t.Fatalf("tally.materialized = %+v, want only {%q: 1}", tally.materialized, joinModeDigest)
		}
	})

	t.Run("first tombstoned mirror wins deterministically over unobserved and later tombstoned mirrors", func(t *testing.T) {
		t.Parallel()
		imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
		unobservedMirror := "0-unobserved.example.net/" + testK8sRepository + "@" + testK8sDigest
		mirrorA := "a-mirror.example.net/" + testK8sRepository + "@" + testK8sDigest
		mirrorB := "b-mirror.example.net/" + testK8sRepository + "@" + testK8sDigest
		envelopes := []facts.Envelope{
			testWorkloadPodTemplateFact("pod-0", "core/v1/pods", "checkout-pod-0", "uid-p0", []string{imageRef}, map[string]string{imageRef: unobservedMirror}, false),
			testWorkloadPodTemplateFact("pod-1", "core/v1/pods", "checkout-pod-1", "uid-p1", []string{imageRef}, map[string]string{imageRef: mirrorA}, false),
			testWorkloadPodTemplateFact("pod-2", "core/v1/pods", "checkout-pod-2", "uid-p2", []string{imageRef}, map[string]string{imageRef: mirrorB}, false),
			testWorkloadPodTemplateFact("deploy-1", "apps/v1/deployments", "checkout", "uid-d", []string{imageRef}, nil, false),
			testWorkloadRelFact("rel-p0", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-0", "apps/v1/deployments", "checkout", false),
			testWorkloadRelFact("rel-p1", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-1", "apps/v1/deployments", "checkout", false),
			testWorkloadRelFact("rel-p2", relKubernetesOwnerReference, "core/v1/pods", "checkout-pod-2", "apps/v1/deployments", "checkout", false),
			k8sSourceManifestWithNode("oci-tomb-a", "a-mirror.example.net", testK8sRepository, testK8sDigest, "oci-descriptor://"+mirrorA, true),
			k8sSourceManifestWithNode("oci-tomb-b", "b-mirror.example.net", testK8sRepository, testK8sDigest, "oci-descriptor://"+mirrorB, true),
		}
		decisions := BuildKubernetesCorrelationDecisions(envelopes)
		deployID := testWorkloadObjectID("apps/v1/deployments", "checkout")
		decision := kubernetesCorrelationByImageRef(decisions)[deployID+"|"+imageRef+"|"]
		assertKubernetesOutcome(t, decision, KubernetesCorrelationStale, driftStaleSource)
		hasA, hasB := false, false
		for _, id := range decision.EvidenceFactIDs {
			if id == "oci-tomb-a" {
				hasA = true
			}
			if id == "oci-tomb-b" {
				hasB = true
			}
		}
		if !hasA || hasB {
			t.Fatalf("EvidenceFactIDs = %v, want oci-tomb-a (first tombstoned mirror) without oci-tomb-b", decision.EvidenceFactIDs)
		}
	})

	t.Run("identity edges sort by relationshipType then factID", func(t *testing.T) {
		t.Parallel()
		idx := kubernetesCorrelationIndex{
			identityEdges: []kubernetesIdentityEdge{
				{fromObjectID: "a", toObjectID: "b", relationshipType: relKubernetesSelectorMatch, factID: "f2"},
				{fromObjectID: "a", toObjectID: "b", relationshipType: relKubernetesOwnerReference, factID: "f3"},
				{fromObjectID: "a", toObjectID: "b", relationshipType: relKubernetesOwnerReference, factID: "f1"},
			},
		}
		idx.sort()
		if idx.identityEdges[0].relationshipType != relKubernetesOwnerReference || idx.identityEdges[0].factID != "f1" {
			t.Fatalf("edge[0] = %+v, want owner_reference/f1", idx.identityEdges[0])
		}
		if idx.identityEdges[1].relationshipType != relKubernetesOwnerReference || idx.identityEdges[1].factID != "f3" {
			t.Fatalf("edge[1] = %+v, want owner_reference/f3", idx.identityEdges[1])
		}
		if idx.identityEdges[2].relationshipType != relKubernetesSelectorMatch || idx.identityEdges[2].factID != "f2" {
			t.Fatalf("edge[2] = %+v, want selector_match/f2", idx.identityEdges[2])
		}
	})
}
