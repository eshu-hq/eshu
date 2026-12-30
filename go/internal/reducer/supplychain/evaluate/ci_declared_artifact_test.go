// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestBuildSupplyChainImpactFindingsBakesCIDeclaredArtifactDigestOnDigestMatch
// proves the #5469 baking rule: a cicd_run_correlation deployment that matches
// the finding through the STRONG digest branch
// (supplyChainDeploymentMatchesFinding's first check) has its own declared
// digest and image ref persisted onto the finding as
// CIDeclaredArtifactDigest/CIDeclaredImageRef, so the query-time version
// resolver can disclose a real CI-declared claim instead of borrowing the
// finding's own SubjectDigest (issue #5469 review finding F1).
func TestBuildSupplyChainImpactFindingsBakesCIDeclaredArtifactDigestOnDigestMatch(t *testing.T) {
	t.Parallel()

	deploymentImageRef := "registry.example.com/api@" + testutil.ImpactSubjectDigest
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-5469", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-5469", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			deploymentImageRef,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			testutil.ImpactSubjectDigest,
			deploymentImageRef,
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-5469"]
	if got.CIDeclaredArtifactDigest != testutil.ImpactSubjectDigest {
		t.Fatalf("CIDeclaredArtifactDigest = %q, want %q", got.CIDeclaredArtifactDigest, testutil.ImpactSubjectDigest)
	}
	if got.CIDeclaredImageRef != deploymentImageRef {
		t.Fatalf("CIDeclaredImageRef = %q, want %q", got.CIDeclaredImageRef, deploymentImageRef)
	}
}

// TestBuildSupplyChainImpactFindingsBakesContradictingDigestOnImageRefMatch
// proves baking is anchored to the STRONG branch that actually matched, not
// to the finding's own SubjectDigest: the deployment here matches only
// through the image-ref identity branch (its own artifact_digest deliberately
// contradicts the finding's SubjectDigest), so the deployment's OWN
// (contradicting) digest is what gets baked -- exactly the real-world case a
// deployment whose tag has moved to a different build represents, and the
// case #5469's version-resolution corroboration needs to disclose as a
// genuine same-axis digest disagreement instead of one that was previously
// architecturally impossible to observe (review finding F2/F3).
func TestBuildSupplyChainImpactFindingsBakesContradictingDigestOnImageRefMatch(t *testing.T) {
	t.Parallel()

	tagImageRef := "registry.example.com/api:v2"
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-5470", 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-5470", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			tagImageRef,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
		// The deployment's own artifact_digest (testImpactOtherDigest)
		// deliberately contradicts the finding's SubjectDigest, so the
		// digest branch cannot match -- only the image-ref equality
		// (tagImageRef == tagImageRef) can, and does.
		testutil.CICDRunCorrelationImpactFact(
			"deploy-1",
			testutil.ImpactOtherDigest,
			tagImageRef,
			testutil.RepositoryID,
			testutil.ImpactEnv,
			string(cicdrun.CICDRunCorrelationExact),
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-5470"]
	if got.RuntimeReachability == "deployed_image" {
		t.Fatalf("RuntimeReachability = deployed_image, want NOT promoted: the deployment's digest contradicts the finding's SubjectDigest")
	}
	if got.CIDeclaredArtifactDigest != testutil.ImpactOtherDigest {
		t.Fatalf("CIDeclaredArtifactDigest = %q, want the deployment's own contradicting digest %q", got.CIDeclaredArtifactDigest, testutil.ImpactOtherDigest)
	}
	if got.CIDeclaredImageRef != tagImageRef {
		t.Fatalf("CIDeclaredImageRef = %q, want %q", got.CIDeclaredImageRef, tagImageRef)
	}
}

// TestBuildSupplyChainImpactFindingsPrefersExactDigestAcrossFactPermutations
// proves immutable subject-digest evidence outranks a mutable image-reference
// match regardless of fact order. The selected digest and image reference must
// still come from one deployment.
func TestBuildSupplyChainImpactFindingsPrefersExactDigestAcrossFactPermutations(t *testing.T) {
	t.Parallel()

	findingImageRef := "registry.example.com/api@" + testutil.ImpactSubjectDigest
	imageRefOnly := testutil.CICDRunCorrelationImpactFact(
		"deploy-image-ref",
		testutil.ImpactOtherDigest,
		findingImageRef,
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationExact),
	)
	imageRefOnlyWithoutDigest := testutil.CICDRunCorrelationImpactFact(
		"deploy-image-ref-no-digest",
		"",
		findingImageRef,
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationExact),
	)
	exactDigest := testutil.CICDRunCorrelationImpactFact(
		"deploy-digest",
		testutil.ImpactSubjectDigest,
		testutil.ImpactOtherImageRef,
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationExact),
	)

	tests := []struct {
		name        string
		deployments []facts.Envelope
	}{
		{
			name:        "conflicting mutable image reference first",
			deployments: []facts.Envelope{imageRefOnly, exactDigest},
		},
		{
			name:        "exact digest before conflicting mutable image reference",
			deployments: []facts.Envelope{exactDigest, imageRefOnly},
		},
		{
			name:        "digestless mutable image reference first",
			deployments: []facts.Envelope{imageRefOnlyWithoutDigest, exactDigest},
		},
		{
			name:        "exact digest before digestless mutable image reference",
			deployments: []facts.Envelope{exactDigest, imageRefOnlyWithoutDigest},
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := buildSupplyChainImpactFindingWithDeployments(
				"CVE-2026-5472",
				findingImageRef,
				test.deployments,
			)
			if got.CIDeclaredArtifactDigest != testutil.ImpactSubjectDigest {
				t.Fatalf("CIDeclaredArtifactDigest = %q, want exact subject digest %q", got.CIDeclaredArtifactDigest, testutil.ImpactSubjectDigest)
			}
			if got.CIDeclaredImageRef != testutil.ImpactOtherImageRef {
				t.Fatalf("CIDeclaredImageRef = %q, want exact-digest deployment ref %q", got.CIDeclaredImageRef, testutil.ImpactOtherImageRef)
			}
		})
	}
}

// TestBuildSupplyChainImpactFindingsUsesFactOrderWithinEqualMatchStrength
// proves fact order is the deterministic tie-break only after match strength.
func TestBuildSupplyChainImpactFindingsUsesFactOrderWithinEqualMatchStrength(t *testing.T) {
	t.Parallel()

	findingImageRef := "registry.example.com/api@" + testutil.ImpactSubjectDigest
	thirdDigest := "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	tests := []struct {
		name        string
		deployments []facts.Envelope
		wantDigest  string
		wantImage   string
	}{
		{
			name: "first exact digest",
			deployments: []facts.Envelope{
				testutil.CICDRunCorrelationImpactFact("deploy-a", testutil.ImpactSubjectDigest, "registry.example.com/api:digest-a", testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
				testutil.CICDRunCorrelationImpactFact("deploy-b", testutil.ImpactSubjectDigest, "registry.example.com/api:digest-b", testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
			},
			wantDigest: testutil.ImpactSubjectDigest,
			wantImage:  "registry.example.com/api:digest-a",
		},
		{
			name: "permuted exact digest",
			deployments: []facts.Envelope{
				testutil.CICDRunCorrelationImpactFact("deploy-b", testutil.ImpactSubjectDigest, "registry.example.com/api:digest-b", testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
				testutil.CICDRunCorrelationImpactFact("deploy-a", testutil.ImpactSubjectDigest, "registry.example.com/api:digest-a", testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
			},
			wantDigest: testutil.ImpactSubjectDigest,
			wantImage:  "registry.example.com/api:digest-b",
		},
		{
			name: "first image reference",
			deployments: []facts.Envelope{
				testutil.CICDRunCorrelationImpactFact("deploy-c", testutil.ImpactOtherDigest, findingImageRef, testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
				testutil.CICDRunCorrelationImpactFact("deploy-d", thirdDigest, findingImageRef, testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
			},
			wantDigest: testutil.ImpactOtherDigest,
			wantImage:  findingImageRef,
		},
		{
			name: "permuted image reference",
			deployments: []facts.Envelope{
				testutil.CICDRunCorrelationImpactFact("deploy-d", thirdDigest, findingImageRef, testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
				testutil.CICDRunCorrelationImpactFact("deploy-c", testutil.ImpactOtherDigest, findingImageRef, testutil.RepositoryID, testutil.ImpactEnv, string(cicdrun.CICDRunCorrelationExact)),
			},
			wantDigest: thirdDigest,
			wantImage:  findingImageRef,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := buildSupplyChainImpactFindingWithDeployments(
				"CVE-2026-5473",
				findingImageRef,
				test.deployments,
			)
			if got.CIDeclaredArtifactDigest != test.wantDigest {
				t.Fatalf("CIDeclaredArtifactDigest = %q, want %q", got.CIDeclaredArtifactDigest, test.wantDigest)
			}
			if got.CIDeclaredImageRef != test.wantImage {
				t.Fatalf("CIDeclaredImageRef = %q, want %q", got.CIDeclaredImageRef, test.wantImage)
			}
		})
	}
}

func buildSupplyChainImpactFindingWithDeployments(
	cveID string,
	findingImageRef string,
	deployments []facts.Envelope,
) scfinding.SupplyChainImpactFinding {
	input := []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", cveID, 9.1),
		testutil.VulnerabilityAffectedPackageFact("affected-1", cveID, testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
		testutil.PackageConsumptionFactWithChain("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"api", "example"}, 2, false),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", testutil.ImpactPURL),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFactWithOutcome(
			"image-1",
			testutil.ImpactSubjectDigest,
			testutil.RepositoryID,
			findingImageRef,
			string(reducercontract.ContainerImageIdentityExactDigest),
		),
	}
	input = append(input, deployments...)
	return findingtest.SupplyChainImpactFindingsByCVE(scevaluate.BuildSupplyChainImpactFindings(input))[cveID]
}

// TestBuildSupplyChainImpactFindingsWeakBranchBakesNoCIDeclaredArtifactIdentity
// proves the fail-closed half of the #5469 baking rule: a deployment that
// matches ONLY through the weak repository+environment+operational-anchor
// branch (#5426's branch 3, supplyChainDeploymentMatchesFinding) makes no
// artifact-identity claim at all, so it must bake neither
// CIDeclaredArtifactDigest nor CIDeclaredImageRef -- even though the
// deployment fact itself carries a (contradicting, unrelated) digest and
// image ref. Baking those would let the weak branch fabricate a CI-declared
// version/digest claim the evidence never actually made (review finding F1's
// root cause).
func TestBuildSupplyChainImpactFindingsWeakBranchBakesNoCIDeclaredArtifactIdentity(t *testing.T) {
	t.Parallel()

	deployment := testutil.CICDRunCorrelationImpactFact(
		"deploy-1",
		testutil.ImpactOtherDigest,
		testutil.ImpactOtherImageRef,
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationExact),
	)
	findings := scevaluate.BuildSupplyChainImpactFindings(testutil.Branch3TestFindingFacts("CVE-2026-5471", deployment))

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-5471"]
	if got.CIDeclaredArtifactDigest != "" {
		t.Fatalf("CIDeclaredArtifactDigest = %q, want empty for a weak-branch-only match", got.CIDeclaredArtifactDigest)
	}
	if got.CIDeclaredImageRef != "" {
		t.Fatalf("CIDeclaredImageRef = %q, want empty for a weak-branch-only match", got.CIDeclaredImageRef)
	}
}
