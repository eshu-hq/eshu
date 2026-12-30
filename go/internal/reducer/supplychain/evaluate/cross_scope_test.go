// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// Production fact shapes differ from the simplified in-repo fixtures: the
// vulnerability affected_package carries the canonical identity package_id
// (e.g. npm://registry.npmjs.org/<name>) and OSV's versionless package purl,
// while the SBOM component carries a version-qualified purl and historically no
// package_id. These constants reproduce that mismatch so the SBOM->image path
// is exercised the way the live ingester produces it.
const (
	crossScopeComponentPURL = "pkg:npm/lodash@4.17.11"
)

// TestBuildSupplyChainImpactFindingsMatchesSBOMComponentByCanonicalPackageID
// proves the canonical-identity bridge: when the SBOM component carries the same
// package_id the vulnerability facts use, the impact finding resolves the
// image_sbom path even though the purls differ by version.
func TestBuildSupplyChainImpactFindingsMatchesSBOMComponentByCanonicalPackageID(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 8.0),
		affectedPackageWithPURLFact("affected-1", "CVE-2026-0001", testutil.CrossScopeAffectedPackageID, testutil.CrossScopeAffectedPURL, "npm", "lodash", "4.17.11", "4.17.21"),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-1", "doc-1", crossScopeComponentPURL, testutil.CrossScopeAffectedPackageID, "4.17.11"),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0001"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability != "image_sbom" {
		t.Fatalf("RuntimeReachability = %q, want image_sbom", got.RuntimeReachability)
	}
	if got.SubjectDigest != testutil.ImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, testutil.ImpactSubjectDigest)
	}
	if !strings.Contains(strings.Join(got.EvidencePath, " -> "), "sbom.component") {
		t.Fatalf("EvidencePath = %#v, want SBOM component path", got.EvidencePath)
	}
}

// TestBuildSupplyChainImpactFindingsMatchesSBOMComponentByVersionStrippedPURL
// proves the defense-in-depth purl bridge: a component that carries only a
// version-qualified purl (no canonical package_id) still resolves against an
// affected_package whose purl is versionless.
func TestBuildSupplyChainImpactFindingsMatchesSBOMComponentByVersionStrippedPURL(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 8.0),
		affectedPackageWithPURLFact("affected-1", "CVE-2026-0001", testutil.CrossScopeAffectedPackageID, testutil.CrossScopeAffectedPURL, "npm", "lodash", "4.17.11", "4.17.21"),
		sbomComponentImpactFactVersion("component-1", "doc-1", crossScopeComponentPURL, "4.17.11"),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0001"]
	if got.RuntimeReachability != "image_sbom" {
		t.Fatalf("RuntimeReachability = %q, want image_sbom via version-stripped purl bridge", got.RuntimeReachability)
	}
}

// TestBuildSupplyChainImpactFindingsRefusesImagePathWithoutAttachment proves the
// widened component match does not weaken the honesty contract: a component that
// matches the affected package by version-stripped purl but carries no
// subject-digest/referrer attachment must not resolve the image_sbom path.
func TestBuildSupplyChainImpactFindingsRefusesImagePathWithoutAttachment(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 8.0),
		affectedPackageWithPURLFact("affected-1", "CVE-2026-0001", testutil.CrossScopeAffectedPackageID, testutil.CrossScopeAffectedPURL, "npm", "lodash", "4.17.11", "4.17.21"),
		testutil.SBOMComponentImpactFact("component-1", "doc-1", crossScopeComponentPURL),
		// No sbom_attestation_attachment and no container_image_identity: the
		// SBOM is present but not attached to an owned image.
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-0001"]
	if got.RuntimeReachability == "image_sbom" {
		t.Fatalf("RuntimeReachability = image_sbom without attachment evidence; honesty contract regressed")
	}
	if got.ImageRef != "" {
		t.Fatalf("ImageRef = %q, want empty without attachment evidence", got.ImageRef)
	}
}

// TestSupplyChainImpactFilterExpandsSBOMComponentByCanonicalPackageID proves the
// cross-scope active-load filter follows the component's canonical package_id so
// the storage active-load can reach affected_package facts in a sibling scope.
func TestSupplyChainImpactFilterExpandsSBOMComponentByCanonicalPackageID(t *testing.T) {
	t.Parallel()

	filter := evidence.SupplyChainImpactFilter([]facts.Envelope{
		testutil.SBOMComponentImpactFactWithPackageID("component-1", "doc-1", crossScopeComponentPURL, testutil.CrossScopeAffectedPackageID),
	})

	if !testutil.StringSliceContains(filter.PackageIDs, testutil.CrossScopeAffectedPackageID) {
		t.Fatalf("filter.PackageIDs = %#v, want canonical package_id %q from SBOM component", filter.PackageIDs, testutil.CrossScopeAffectedPackageID)
	}
}

func TestSupplyChainImpactFilterDerivesPackageIDFromPURLOnlyAffectedPackage(t *testing.T) {
	t.Parallel()

	filter := evidence.SupplyChainImpactFilter([]facts.Envelope{
		affectedPackageWithPURLFact(
			"affected-purl-only",
			"CVE-2026-3176",
			"",
			testutil.CrossScopeAffectedPURL,
			"npm",
			"lodash",
			"4.17.11",
			"4.17.21",
		),
	})

	if !testutil.StringSliceContains(filter.PackageIDs, testutil.CrossScopeAffectedPackageID) {
		t.Fatalf("filter.PackageIDs = %#v, want canonical package_id %q from affected package purl", filter.PackageIDs, testutil.CrossScopeAffectedPackageID)
	}
}

// affectedPackageWithPURLFact builds an affected_package fact that, unlike the
// simplified helper, sets the versionless package purl the OSV collector emits.
// advisory_id is set equal to cveID: every real collector source always sets
// it, so a fixture without it was never realistic collector output.
func affectedPackageWithPURLFact(
	factID string,
	cveID string,
	packageID string,
	purl string,
	ecosystem string,
	name string,
	affectedVersion string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":            cveID,
			"advisory_id":       cveID,
			"package_id":        packageID,
			"purl":              purl,
			"ecosystem":         ecosystem,
			"package_name":      name,
			"affected_versions": []any{affectedVersion},
			"fixed_versions":    []any{fixedVersion},
		},
	}
}

func sbomComponentImpactFactVersion(factID, documentID, purl, version string) facts.Envelope {
	envelope := testutil.SBOMComponentImpactFact(factID, documentID, purl)
	envelope.Payload["version"] = version
	return envelope
}
