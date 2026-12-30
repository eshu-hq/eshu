// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

const (
	testK8sOCIRepositoryID = "oci-registry://registry.example/api"
	testK8sOtherDigest     = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	testK8sCVE             = "CVE-2026-13512"
	testK8sFactID          = "k8s-corr-1"
)

// kubernetesCorrelationImpactFact builds one reducer_kubernetes_correlation
// image decision as PostgresKubernetesCorrelationWriter persists it.
func kubernetesCorrelationImpactFact(
	factID string,
	sourceDigest string,
	outcome string,
	joinMode string,
	provenanceOnly bool,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: kubernetescorrelation.KubernetesCorrelationFactKind,
		ScopeID:  "kubernetes-cluster:prod-east",
		Payload: map[string]any{
			"reducer_domain":     "kubernetes_correlation",
			"cluster_id":         "prod-east",
			"workload_object_id": "k8s://prod-east/payments/Deployment/api",
			"namespace":          "payments",
			"workload_name":      "api",
			"image_ref":          "registry.example/api@" + sourceDigest,
			"source_digest":      sourceDigest,
			"join_mode":          joinMode,
			"outcome":            outcome,
			"provenance_only":    provenanceOnly,
		},
	}
}

// kubernetesRuntimeBaseFacts is a vulnerable SBOM component on an image whose
// identity row carries an OCI registry repository_id and one git source
// repository, plus workload and service-catalog evidence for that git
// repository. Without runtime proof the finding's RepositoryID is the OCI
// id, which no workload or service record can join.
func kubernetesRuntimeBaseFacts(sourceRepositoryIDs ...string) []facts.Envelope {
	if len(sourceRepositoryIDs) == 0 {
		sourceRepositoryIDs = []string{testutil.RepositoryID}
	}
	return []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", testK8sCVE, 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", testK8sCVE, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithSourceRepositoryIDs("image-1", testutil.ImpactSubjectDigest, testK8sOCIRepositoryID, sourceRepositoryIDs...),
		testutil.WorkloadIdentityImpactFact("workload-1", testutil.RepositoryID, testutil.ImpactWorkloadID),
		testutil.ServiceCatalogCorrelationImpactFact(
			"catalog-1", testutil.RepositoryID, testutil.ImpactServiceID, testutil.ImpactWorkloadID,
			string(servicecatalog.ServiceCatalogCorrelationExact), "matches", false,
		),
	}
}

func buildKubernetesRuntimeFinding(t *testing.T, envelopes []facts.Envelope) scfinding.SupplyChainImpactFinding {
	t.Helper()
	got, ok := findingtest.SupplyChainImpactFindingsByCVE(scevaluate.BuildSupplyChainImpactFindings(envelopes))[testK8sCVE]
	if !ok {
		t.Fatalf("no finding for %s", testK8sCVE)
	}
	return got
}

// The image-SBOM baseline: no runtime proof, so the OCI repository id joins
// no workload or service. This pins that the bridge below is what adds them.
func TestKubernetesRuntimeBaselineImageSBOMFindingHasNoServiceImpact(t *testing.T) {
	t.Parallel()

	got := buildKubernetesRuntimeFinding(t, kubernetesRuntimeBaseFacts())

	if got.RepositoryID != testK8sOCIRepositoryID {
		t.Fatalf("RepositoryID = %q, want the OCI registry id %q", got.RepositoryID, testK8sOCIRepositoryID)
	}
	if len(got.ServiceIDs) != 0 || len(got.WorkloadIDs) != 0 {
		t.Fatalf("ServiceIDs=%v WorkloadIDs=%v, want none without runtime proof", got.ServiceIDs, got.WorkloadIDs)
	}
	if got.RuntimeReachability == "deployed_image" {
		t.Fatalf("RuntimeReachability = deployed_image, want no runtime promotion without runtime proof")
	}
}

// Positive: an exact Kubernetes digest decision proves the vulnerable digest
// runs, and the image's single git source repository then bridges the finding
// to that repository's workloads, services, and owners. The finding identity
// field RepositoryID is left unchanged.
func TestKubernetesRuntimeExactDigestBridgesServiceImpact(t *testing.T) {
	t.Parallel()

	for _, joinMode := range []string{"digest", "owned_pod_cri_digest"} {
		t.Run(joinMode, func(t *testing.T) {
			t.Parallel()

			envelopes := append(kubernetesRuntimeBaseFacts(),
				kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
					string(kubernetescorrelation.KubernetesCorrelationExact), joinMode, false))
			got := buildKubernetesRuntimeFinding(t, envelopes)

			if got.RepositoryID != testK8sOCIRepositoryID {
				t.Fatalf("RepositoryID = %q, want unchanged %q (finding identity)", got.RepositoryID, testK8sOCIRepositoryID)
			}
			if got.RuntimeReachability != "deployed_image" {
				t.Fatalf("RuntimeReachability = %q, want deployed_image", got.RuntimeReachability)
			}
			testutil.AssertContainsString(t, got.ServiceIDs, testutil.ImpactServiceID)
			testutil.AssertContainsString(t, got.WorkloadIDs, testutil.ImpactWorkloadID)
			testutil.AssertContainsString(t, got.CatalogOwnerRefs, "team:default/platform")
			testutil.AssertContainsString(t, got.EvidencePath, kubernetescorrelation.KubernetesCorrelationFactKind)
			testutil.AssertContainsString(t, got.EvidenceFactIDs, testK8sFactID)
			testutil.AssertNotContainsString(t, got.MissingEvidence, "service evidence missing")
			testutil.AssertNotContainsString(t, got.MissingEvidence, "workload evidence missing")
		})
	}
}

// Negative and ambiguous: every non-promotable decision for the finding's
// digest is withheld from attribution and named in missing evidence.
func TestKubernetesRuntimeNonExactDecisionsAreWithheld(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		envelope    facts.Envelope
		wantMissing string
	}{
		{
			name: "stale",
			envelope: kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
				string(kubernetescorrelation.KubernetesCorrelationStale), "", true),
			wantMissing: "kubernetes runtime evidence stale",
		},
		{
			name: "derived_tag",
			envelope: kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
				string(kubernetescorrelation.KubernetesCorrelationDerived), "repository_tag", true),
			wantMissing: "kubernetes runtime evidence derived",
		},
		{
			name: "ambiguous_candidates",
			envelope: func() facts.Envelope {
				env := kubernetesCorrelationImpactFact(testK8sFactID, "",
					string(kubernetescorrelation.KubernetesCorrelationAmbiguous), "", true)
				env.Payload["candidate_source_digests"] = []any{testutil.ImpactSubjectDigest, testK8sOtherDigest}
				return env
			}(),
			wantMissing: "kubernetes runtime evidence ambiguous",
		},
		{
			name: "exact_provenance_only",
			envelope: kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
				string(kubernetescorrelation.KubernetesCorrelationExact), "digest", true),
			wantMissing: "kubernetes runtime evidence provenance-only",
		},
		{
			name: "exact_tag_join_mode",
			envelope: kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
				string(kubernetescorrelation.KubernetesCorrelationExact), "repository_tag", false),
			wantMissing: "kubernetes runtime evidence unsupported",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), tc.envelope))

			if len(got.ServiceIDs) != 0 || len(got.WorkloadIDs) != 0 {
				t.Fatalf("ServiceIDs=%v WorkloadIDs=%v, want none from a non-promotable decision", got.ServiceIDs, got.WorkloadIDs)
			}
			if got.RuntimeReachability == "deployed_image" {
				t.Fatalf("RuntimeReachability = deployed_image, want no promotion from a non-promotable decision")
			}
			testutil.AssertNotContainsString(t, got.EvidencePath, kubernetescorrelation.KubernetesCorrelationFactKind)
			testutil.AssertNotContainsString(t, got.EvidenceFactIDs, testK8sFactID)
			testutil.AssertContainsString(t, got.MissingEvidence, tc.wantMissing)
		})
	}
}

// Negative: an exact decision for a different digest, a tombstoned exact
// decision, and a workload identity-edge decision carry no runtime proof for
// this finding and leave no trace on it.
func TestKubernetesRuntimeUnrelatedDecisionsLeaveNoTrace(t *testing.T) {
	t.Parallel()

	tombstoned := kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
		string(kubernetescorrelation.KubernetesCorrelationExact), "digest", false)
	tombstoned.IsTombstone = true
	identityEdge := kubernetesCorrelationImpactFact(testK8sFactID, "",
		string(kubernetescorrelation.KubernetesCorrelationExact), "", false)
	identityEdge.Payload["image_ref"] = ""
	identityEdge.Payload["identity_edge_key"] = "k8s://a->k8s://b"

	cases := map[string]facts.Envelope{
		"mismatched_digest": kubernetesCorrelationImpactFact(testK8sFactID, testK8sOtherDigest,
			string(kubernetescorrelation.KubernetesCorrelationExact), "digest", false),
		"tombstoned":    tombstoned,
		"identity_edge": identityEdge,
	}
	for name, envelope := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), envelope))

			if len(got.ServiceIDs) != 0 || got.RuntimeReachability == "deployed_image" {
				t.Fatalf("ServiceIDs=%v reach=%q, want no attribution", got.ServiceIDs, got.RuntimeReachability)
			}
			testutil.AssertNotContainsString(t, got.EvidenceFactIDs, testK8sFactID)
			for _, missing := range got.MissingEvidence {
				if len(missing) >= len("kubernetes runtime") && missing[:len("kubernetes runtime")] == "kubernetes runtime" {
					t.Fatalf("MissingEvidence = %v, want no kubernetes runtime entry for an unrelated decision", got.MissingEvidence)
				}
			}
		})
	}
}

// Ambiguous source repository: the digest is proven running, but the image
// names two git source repositories, so no single repository can be joined.
// The runtime proof stands; service attribution is withheld and named.
func TestKubernetesRuntimeAmbiguousSourceRepositoryWithholdsServices(t *testing.T) {
	t.Parallel()

	envelopes := append(kubernetesRuntimeBaseFacts(testutil.RepositoryID, "repo://example/other"),
		kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
			string(kubernetescorrelation.KubernetesCorrelationExact), "digest", false))
	got := buildKubernetesRuntimeFinding(t, envelopes)

	if got.RuntimeReachability != "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, want deployed_image: the digest is proven running", got.RuntimeReachability)
	}
	if len(got.ServiceIDs) != 0 || len(got.WorkloadIDs) != 0 {
		t.Fatalf("ServiceIDs=%v WorkloadIDs=%v, want none: no single source repository", got.ServiceIDs, got.WorkloadIDs)
	}
	testutil.AssertContainsString(t, got.EvidenceFactIDs, testK8sFactID)
	testutil.AssertContainsString(t, got.MissingEvidence, "kubernetes runtime image source repository unresolved")
}

// Exact and stale decisions for the same digest: the exact one is runtime
// proof, and the stale sibling still surfaces as missing evidence.
func TestKubernetesRuntimeExactWinsOverStaleSibling(t *testing.T) {
	t.Parallel()

	envelopes := append(kubernetesRuntimeBaseFacts(),
		kubernetesCorrelationImpactFact("k8s-stale", testutil.ImpactSubjectDigest,
			string(kubernetescorrelation.KubernetesCorrelationStale), "", true),
		kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
			string(kubernetescorrelation.KubernetesCorrelationExact), "digest", false))
	got := buildKubernetesRuntimeFinding(t, envelopes)

	testutil.AssertContainsString(t, got.ServiceIDs, testutil.ImpactServiceID)
	if !slices.Contains(got.EvidenceFactIDs, testK8sFactID) || slices.Contains(got.EvidenceFactIDs, "k8s-stale") {
		t.Fatalf("EvidenceFactIDs = %v, want the exact decision only", got.EvidenceFactIDs)
	}
	if got.RuntimeReachability != "deployed_image" {
		t.Fatalf("RuntimeReachability = %q, want deployed_image", got.RuntimeReachability)
	}
	// Same convention as the deployment matcher: a sibling decision that
	// cannot prove runtime is still named, even when another one does.
	testutil.AssertContainsString(t, got.MissingEvidence, "kubernetes runtime evidence stale")
}

// Duplicate and re-ingested producer deliveries converge to one deterministic
// consumer finding and quiesce across repeated replays with no duplicate hops
// or fact IDs.
func TestKubernetesRuntimeDuplicateReingestionQuiesces(t *testing.T) {
	t.Parallel()

	exact := kubernetesCorrelationImpactFact(testK8sFactID, testutil.ImpactSubjectDigest,
		string(kubernetescorrelation.KubernetesCorrelationExact), "digest", false)
	singleRun := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), exact))
	duplicateDelivery := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), exact, exact))

	if !slices.Equal(duplicateDelivery.EvidenceFactIDs, singleRun.EvidenceFactIDs) {
		t.Fatalf("duplicate EvidenceFactIDs = %v, want %v", duplicateDelivery.EvidenceFactIDs, singleRun.EvidenceFactIDs)
	}
	if !slices.Equal(duplicateDelivery.EvidencePath, singleRun.EvidencePath) {
		t.Fatalf("duplicate EvidencePath = %v, want %v", duplicateDelivery.EvidencePath, singleRun.EvidencePath)
	}
	if !slices.Equal(duplicateDelivery.ServiceIDs, singleRun.ServiceIDs) || !slices.Equal(duplicateDelivery.WorkloadIDs, singleRun.WorkloadIDs) {
		t.Fatalf("duplicate attribution ServiceIDs=%v WorkloadIDs=%v, want %v / %v",
			duplicateDelivery.ServiceIDs, duplicateDelivery.WorkloadIDs, singleRun.ServiceIDs, singleRun.WorkloadIDs)
	}
	if duplicateDelivery.RuntimeReachability != singleRun.RuntimeReachability {
		t.Fatalf("duplicate RuntimeReachability = %q, want %q", duplicateDelivery.RuntimeReachability, singleRun.RuntimeReachability)
	}

	reingested := kubernetesCorrelationImpactFact("k8s-corr-reingested", testutil.ImpactSubjectDigest,
		string(kubernetescorrelation.KubernetesCorrelationExact), "owned_pod_cri_digest", false)
	firstReplay := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), exact, reingested))
	secondReplay := buildKubernetesRuntimeFinding(t, append(kubernetesRuntimeBaseFacts(), reingested, exact))

	if !slices.Equal(firstReplay.EvidenceFactIDs, secondReplay.EvidenceFactIDs) {
		t.Fatalf("reordered replay EvidenceFactIDs = %v vs %v", firstReplay.EvidenceFactIDs, secondReplay.EvidenceFactIDs)
	}
	if !slices.Equal(firstReplay.EvidencePath, secondReplay.EvidencePath) {
		t.Fatalf("reordered replay EvidencePath = %v vs %v", firstReplay.EvidencePath, secondReplay.EvidencePath)
	}
	hopCount := 0
	for _, hop := range firstReplay.EvidencePath {
		if hop == kubernetescorrelation.KubernetesCorrelationFactKind {
			hopCount++
		}
	}
	if hopCount != 1 {
		t.Fatalf("EvidencePath = %v, want kubernetes_correlation hop recorded once", firstReplay.EvidencePath)
	}
}
