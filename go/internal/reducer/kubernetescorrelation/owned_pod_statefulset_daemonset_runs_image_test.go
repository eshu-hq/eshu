// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetescorrelation

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// TestOwnedPodCRIDigestRollupStatefulSetDaemonSetRunsImage is the Defect 2
// regression (#13587): owned-Pod CRI digest propagation must produce
// RUNS_IMAGE edge candidates (resolution_mode owned_pod_cri_digest) for
// BOTH apps/v1/statefulsets and apps/v1/daemonsets, not only Deployments.
// Production propagation already walks owner_reference chains generically;
// this test pins the two controller kinds explicitly.
func TestOwnedPodCRIDigestRollupStatefulSetDaemonSetRunsImage(t *testing.T) {
	t.Parallel()

	imageRef := testK8sRegistry + "/" + testK8sRepository + ":v1.2.3"
	resolvedDigest := testK8sRegistry + "/" + testK8sRepository + "@" + testK8sDigest

	cases := []struct {
		name       string
		controller string // group_version_resource
		workload   string
	}{
		{name: "statefulset", controller: "apps/v1/statefulsets", workload: "ledger"},
		{name: "daemonset", controller: "apps/v1/daemonsets", workload: "node-agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testWorkloadPodTemplateFact("ctrl-1", tc.controller, tc.workload, "uid-ctrl", []string{imageRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", tc.workload+"-pod-1", "uid-pod", []string{imageRef}, map[string]string{imageRef: resolvedDigest}, false),
				testWorkloadRelFact("rel-pod-ctrl", relKubernetesOwnerReference, "core/v1/pods", tc.workload+"-pod-1", tc.controller, tc.workload, false),
				k8sSourceManifestWithNode("oci-1", testK8sRegistry, testK8sRepository, testK8sDigest, testCheckoutDescriptorID(), false),
			}
			controllerID := testWorkloadObjectID(tc.controller, tc.workload)

			rows, tally, quarantined, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
			if err != nil {
				t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
			}
			if len(quarantined) != 0 {
				t.Fatalf("quarantined = %d, want 0", len(quarantined))
			}
			if tally.materialized["owned_pod_cri_digest"] != 1 {
				t.Fatalf("tally.materialized[owned_pod_cri_digest] = %d, want 1 RUNS_IMAGE candidate for %s", tally.materialized["owned_pod_cri_digest"], tc.controller)
			}
			var controllerRow map[string]any
			for _, row := range rows {
				if payloadcore.AnyToString(row["workload_uid"]) == controllerID {
					controllerRow = row
				}
			}
			if controllerRow == nil {
				t.Fatalf("no RUNS_IMAGE candidate row for controller %s in %v", controllerID, rows)
			}
			if got := payloadcore.AnyToString(controllerRow["resolution_mode"]); got != "owned_pod_cri_digest" {
				t.Fatalf("controller resolution_mode = %q, want owned_pod_cri_digest", got)
			}
			if got := payloadcore.AnyToString(controllerRow["source_digest"]); got != testK8sDigest {
				t.Fatalf("controller source_digest = %q, want %q", got, testK8sDigest)
			}
			if got := payloadcore.AnyToString(controllerRow["source_uid"]); got != testCheckoutDescriptorID() {
				t.Fatalf("controller source_uid = %q, want %q", got, testCheckoutDescriptorID())
			}
		})
	}
}

// TestOwnedPodCRIDigestRollupUncollectedRegistryProducesNoRunsImage proves
// the negative direction: when the CRI-resolved digest's registry content
// was never collected (no OCI source observation), neither controller kind
// receives a fabricated RUNS_IMAGE candidate; the decision stays
// unresolved/provenance-only and zero edge rows are emitted.
func TestOwnedPodCRIDigestRollupUncollectedRegistryProducesNoRunsImage(t *testing.T) {
	t.Parallel()

	uncollectedRef := "registry.uncollected.example.net/team/ledger:v9.9.9"
	uncollectedDigest := "registry.uncollected.example.net/team/ledger@" + testK8sDigest

	cases := []struct {
		name       string
		controller string
		workload   string
	}{
		{name: "statefulset uncollected registry", controller: "apps/v1/statefulsets", workload: "ledger"},
		{name: "daemonset uncollected registry", controller: "apps/v1/daemonsets", workload: "node-agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testWorkloadPodTemplateFact("ctrl-1", tc.controller, tc.workload, "uid-ctrl", []string{uncollectedRef}, nil, false),
				testWorkloadPodTemplateFact("pod-1", "core/v1/pods", tc.workload+"-pod-1", "uid-pod", []string{uncollectedRef}, map[string]string{uncollectedRef: uncollectedDigest}, false),
				testWorkloadRelFact("rel-pod-ctrl", relKubernetesOwnerReference, "core/v1/pods", tc.workload+"-pod-1", tc.controller, tc.workload, false),
				// Deliberately no OCI source manifest fact: the registry
				// digest the CRI resolved was never collected.
			}
			controllerID := testWorkloadObjectID(tc.controller, tc.workload)

			decisions := BuildKubernetesCorrelationDecisions(envelopes)
			decision, ok := kubernetesCorrelationByImageRef(decisions)[controllerID+"|"+uncollectedRef+"|"]
			if !ok {
				t.Fatalf("missing controller decision for %s", controllerID)
			}
			assertKubernetesOutcome(t, decision, KubernetesCorrelationUnresolved, driftMissingSource)
			if !decision.ProvenanceOnly {
				t.Fatal("uncollected-registry controller ProvenanceOnly = false, want true")
			}

			rows, _, _, err := ExtractKubernetesCorrelationEdgeRows(envelopes)
			if err != nil {
				t.Fatalf("ExtractKubernetesCorrelationEdgeRows error = %v", err)
			}
			for _, row := range rows {
				if payloadcore.AnyToString(row["workload_uid"]) == controllerID {
					t.Fatalf("fabricated RUNS_IMAGE candidate for uncollected registry: %v", row)
				}
			}
		})
	}
}
