// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// TestSBOMMultiSubjectClassifiesEachImageVersion proves that one affected
// package can describe different installed versions in separate images.
func TestSBOMMultiSubjectClassifiesEachImageVersion(t *testing.T) {
	t.Parallel()
	const digestAffected = "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const digestFixed = "sha256:" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	base := []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-multi", "CVE-2026-91913", 8.0),
		testutil.VulnerabilityAffectedPackageMalformedRangeFact("affected-multi", "CVE-2026-91913", testutil.CrossScopeAffectedPackageID, "npm", "lodash", "4.17.11", "4.17.21"),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-affected", "doc-affected", "pkg:npm/lodash@4.17.12", testutil.CrossScopeAffectedPackageID, "4.17.12"),
		testutil.SBOMAttachmentImpactFact("attachment-affected", "doc-affected", digestAffected),
		testutil.ContainerImageIdentityImpactFact("image-affected", digestAffected, testutil.RepositoryID),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-fixed", "doc-fixed", "pkg:npm/lodash@4.17.21", testutil.CrossScopeAffectedPackageID, "4.17.21"),
		testutil.SBOMAttachmentImpactFact("attachment-fixed", "doc-fixed", digestFixed),
		testutil.ContainerImageIdentityImpactFact("image-fixed", digestFixed, testutil.RepositoryID),
	}
	for _, reverse := range []bool{false, true} {
		input := slices.Clone(base)
		if reverse {
			slices.Reverse(input)
		}
		findings := scevaluate.BuildSupplyChainImpactFindings(input)
		if len(findings) != 2 {
			t.Fatalf("reverse=%t findings=%d, want two image findings: %#v", reverse, len(findings), findings)
		}
		byDigest := map[string]scfinding.SupplyChainImpactFinding{}
		for _, finding := range findings {
			byDigest[finding.SubjectDigest] = finding
		}
		for _, tc := range []struct {
			digest, version string
			status          scfinding.SupplyChainImpactStatus
		}{
			{digestAffected, "4.17.12", scfinding.SupplyChainImpactAffectedExact},
			{digestFixed, "4.17.21", scfinding.SupplyChainImpactNotAffectedKnownFixed},
		} {
			got, ok := byDigest[tc.digest]
			if !ok || got.ObservedVersion != tc.version || got.Status != tc.status || !strings.Contains(strings.Join(got.EvidenceFactIDs, ","), "component-") {
				t.Fatalf("reverse=%t digest=%s finding=%#v, want version=%s status=%s", reverse, tc.digest, got, tc.version, tc.status)
			}
		}
	}
}

// TestSBOMMultiSubjectSameDigestVersionsAndDuplicates keeps distinct installed
// versions for one image while coalescing equivalent duplicate observations.
func TestSBOMMultiSubjectSameDigestVersionsAndDuplicates(t *testing.T) {
	t.Parallel()
	facts := testutil.SBOMVersionGuardEnvelopes("4.17.12", "pkg:npm/lodash@4.17.12")
	fixed := testutil.SBOMComponentImpactFactWithPackageIDVersion("fixed", "doc-fixed", "pkg:npm/lodash@4.17.21", testutil.CrossScopeAffectedPackageID, "4.17.21")
	facts = append(facts, fixed, testutil.SBOMAttachmentImpactFact("fixed-attachment", "doc-fixed", testutil.ImpactSubjectDigest))
	duplicate := testutil.SBOMComponentImpactFactWithPackageIDVersion("duplicate", "doc-duplicate", "pkg:npm/lodash@4.17.12", testutil.CrossScopeAffectedPackageID, "4.17.12")
	facts = append(facts, duplicate, testutil.SBOMAttachmentImpactFact("duplicate-attachment", "doc-duplicate", testutil.ImpactSubjectDigest))
	got := scevaluate.BuildSupplyChainImpactFindings(facts)
	if len(got) != 2 {
		t.Fatalf("findings=%d, want two versions after duplicate coalescing: %#v", len(got), got)
	}
	statuses := map[string]scfinding.SupplyChainImpactStatus{}
	for _, finding := range got {
		statuses[finding.ObservedVersion] = finding.Status
	}
	if statuses["4.17.12"] != scfinding.SupplyChainImpactAffectedExact || statuses["4.17.21"] != scfinding.SupplyChainImpactNotAffectedKnownFixed {
		t.Fatalf("versions/statuses=%v", statuses)
	}
}

// TestSBOMMultiSubjectRejectsInvalidSiblingAndConflictingAttachment checks
// invalid or contradictory document bindings cannot erase a valid sibling.
func TestSBOMMultiSubjectRejectsInvalidSiblingAndConflictingAttachment(t *testing.T) {
	t.Parallel()
	base := testutil.SBOMVersionGuardEnvelopes("4.17.12", "pkg:npm/lodash@4.17.12")
	invalid := testutil.SBOMComponentImpactFactWithPackageIDVersion("invalid", "doc-invalid", "pkg:npm/lodash@4.17.21", testutil.CrossScopeAffectedPackageID, "4.17.21")
	attachment := testutil.SBOMAttachmentImpactFact("invalid-attachment", "doc-invalid", "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	attachment.Payload["attachment_status"] = "subject_mismatch"
	base = append(base, invalid, attachment)
	conflict := testutil.SBOMAttachmentImpactFact("conflict-attachment", "doc-invalid", testutil.ImpactSubjectDigest)
	base = append(base, conflict)
	for _, reverse := range []bool{false, true} {
		input := slices.Clone(base)
		if reverse {
			slices.Reverse(input)
		}
		got := scevaluate.BuildSupplyChainImpactFindings(input)
		if len(got) != 1 || got[0].SubjectDigest != testutil.ImpactSubjectDigest || got[0].ObservedVersion != "4.17.12" {
			t.Fatalf("reverse=%t findings=%#v", reverse, got)
		}
	}
}

// TestSBOMMultiSubjectKeepsUnassociatedConsumptionSeparate prevents a
// package-level manifest version or repository from being assigned to an image.
func TestSBOMMultiSubjectKeepsUnassociatedConsumptionSeparate(t *testing.T) {
	t.Parallel()
	facts := testutil.SBOMVersionGuardEnvelopes("4.17.21", "pkg:npm/lodash@4.17.21")
	consume := testutil.PackageConsumptionFactWithRange("consume-unrelated", testutil.CrossScopeAffectedPackageID, "repo://unrelated", "4.17.12")
	facts = append(facts, consume)
	got := scevaluate.BuildSupplyChainImpactFindings(facts)
	if len(got) != 2 {
		t.Fatalf("findings=%d, want image plus manifest: %#v", len(got), got)
	}
	for _, finding := range got {
		if finding.SubjectDigest == testutil.ImpactSubjectDigest {
			if finding.RepositoryID == "repo://unrelated" || slices.Contains(finding.EvidenceFactIDs, consume.FactID) || finding.Status != scfinding.SupplyChainImpactNotAffectedKnownFixed {
				t.Fatalf("unrelated consumption leaked into image: %#v", finding)
			}
		} else if finding.RepositoryID != "repo://unrelated" || finding.Status != scfinding.SupplyChainImpactAffectedExact {
			t.Fatalf("separate manifest path lost: %#v", finding)
		}
	}
}

// TestSBOMSubjectOSJoinRequiresSameScanDigest checks scanner scope and
// generation bind OS evidence to the image before it may affect that image.
func TestSBOMSubjectOSJoinRequiresSameScanDigest(t *testing.T) {
	t.Parallel()
	const (
		packageID = "pkg:rpm/redhat/openssl"
		digestA   = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		digestB   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	for _, tc := range []struct {
		name, analysisDigest string
		wantJoined           bool
	}{
		{"same digest", digestA, true},
		{"other digest", digestB, false},
		{"missing digest", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope, generation := "scan-os-subject", "generation-os-subject"
			os := testutil.OSPackageFact("os-subject", scope, map[string]any{
				"distro": "redhat", "distro_version": "9.2", "package_manager": "rpm",
				"name": "openssl", "epoch": "1", "upstream_version": "3.0.7",
				"distro_release": "18.el9_2", "arch": "x86_64", "source_package": "openssl",
				"repository_class": "vendor", "vendor_advisory_source": "redhat",
				"installed_version_raw": "1:3.0.7-18.el9_2",
				"purl":                  "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2?arch=x86_64&distro=redhat-9.2",
			})
			os.GenerationID = generation
			input := []facts.Envelope{
				testutil.VulnerabilityCVEFactWithProvenance("cve-os-subject", "CVE-2026-91914", "redhat", "RHSA-2026:91914", 7.8, "", "HIGH", "2026-05-31T12:00:00Z"),
				testutil.VulnerabilityAffectedPackageFactWithSource("affected-os-subject", "CVE-2026-91914", "redhat", "RHSA-2026:91914", packageID, "redhat", "openssl", "1:3.0.7-18.el9_2", "1:3.0.7-20.el9_2"),
				testutil.SBOMComponentImpactFactWithPackageIDVersion("component-os-subject", "doc-os-subject", "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2", packageID, "1:3.0.7-18.el9_2"),
				testutil.SBOMAttachmentImpactFact("attachment-os-subject", "doc-os-subject", digestA),
				testutil.ContainerImageIdentityImpactFact("image-os-subject", digestA, testutil.RepositoryID),
				os,
			}
			if tc.analysisDigest != "" {
				input = append(input, testutil.ScannerWorkerAnalysisFact(scope, generation, tc.analysisDigest, "registry.example/os@"+tc.analysisDigest))
			}
			findings := scevaluate.BuildSupplyChainImpactFindings(input)
			var image *scfinding.SupplyChainImpactFinding
			for i := range findings {
				if findings[i].SubjectDigest == digestA {
					image = &findings[i]
				}
			}
			if image == nil || slices.Contains(image.EvidenceFactIDs, os.FactID) != tc.wantJoined {
				t.Fatalf("analysis=%q image=%#v findings=%#v", tc.analysisDigest, image, findings)
			}
			if !tc.wantJoined && len(findings) != 2 {
				t.Fatalf("analysis=%q findings=%d, want separate OS path", tc.analysisDigest, len(findings))
			}
		})
	}
}

// TestSBOMSubjectConflictingOSVersionKeepsSBOMIdentity prevents a matching
// scan digest from silently replacing the SBOM's versioned package identity.
func TestSBOMSubjectConflictingOSVersionKeepsSBOMIdentity(t *testing.T) {
	t.Parallel()
	const (
		packageID = "pkg:rpm/redhat/openssl"
		digest    = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	os := testutil.OSPackageFact("os-conflict", "scan-os-conflict", map[string]any{
		"distro": "redhat", "distro_version": "9.2", "package_manager": "rpm",
		"name": "openssl", "epoch": "1", "upstream_version": "3.0.7",
		"distro_release": "19.el9_2", "arch": "x86_64", "source_package": "openssl",
		"repository_class": "vendor", "vendor_advisory_source": "redhat",
		"installed_version_raw": "1:3.0.7-19.el9_2",
		"purl":                  "pkg:rpm/redhat/openssl@1:3.0.7-19.el9_2?arch=x86_64&distro=redhat-9.2",
	})
	os.GenerationID = "generation-conflict"
	const sbomPURL = "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2"
	input := []facts.Envelope{
		testutil.VulnerabilityCVEFactWithProvenance("cve-conflict", "CVE-2026-91914", "redhat", "RHSA-2026:91914", 7.8, "", "HIGH", "2026-05-31T12:00:00Z"),
		testutil.VulnerabilityAffectedPackageFactWithSource("affected-conflict", "CVE-2026-91914", "redhat", "RHSA-2026:91914", packageID, "redhat", "openssl", "1:3.0.7-18.el9_2", "1:3.0.7-20.el9_2"),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-conflict", "doc-conflict", sbomPURL, packageID, "1:3.0.7-18.el9_2"),
		testutil.SBOMAttachmentImpactFact("attachment-conflict", "doc-conflict", digest),
		testutil.ContainerImageIdentityImpactFact("image-conflict", digest, testutil.RepositoryID),
		os,
		testutil.ScannerWorkerAnalysisFact(os.ScopeID, os.GenerationID, digest, "registry.example/os@"+digest),
	}
	got := findingtest.SupplyChainImpactFindingForDigest(t, scevaluate.BuildSupplyChainImpactFindings(input), digest)
	if got.Status != scfinding.SupplyChainImpactPossiblyAffected || got.MatchReason != scversion.SupplyChainVersionReasonSBOMVersionConflict || got.ObservedVersion != "1:3.0.7-18.el9_2" || got.PURL != sbomPURL {
		t.Fatalf("conflicting OS version overwrote SBOM identity: status=%q reason=%q version=%q purl=%q", got.Status, got.MatchReason, got.ObservedVersion, got.PURL)
	}
}

// TestSBOMSubjectRejectsConflictingScannerDigests requires one scan scope and
// generation to resolve one digest before its OS fact may join an SBOM image.
func TestSBOMSubjectRejectsConflictingScannerDigests(t *testing.T) {
	t.Parallel()
	const (
		packageID = "pkg:rpm/redhat/openssl"
		digestA   = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		digestB   = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	os := testutil.OSPackageFact("os-two-digests", "scan-two-digests", map[string]any{
		"distro": "redhat", "distro_version": "9.2", "package_manager": "rpm",
		"name": "openssl", "epoch": "1", "upstream_version": "3.0.7",
		"distro_release": "18.el9_2", "arch": "x86_64", "source_package": "openssl",
		"repository_class": "vendor", "vendor_advisory_source": "redhat",
		"installed_version_raw": "1:3.0.7-18.el9_2",
		"purl":                  "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2?arch=x86_64&distro=redhat-9.2",
	})
	os.GenerationID = "generation-two-digests"
	analysisA := testutil.ScannerWorkerAnalysisFact(os.ScopeID, os.GenerationID, digestA, "registry.example/os@"+digestA)
	analysisB := testutil.ScannerWorkerAnalysisFact(os.ScopeID, os.GenerationID, digestB, "registry.example/os@"+digestB)
	analysisB.FactID += ":other-analyzer"
	base := []facts.Envelope{
		testutil.VulnerabilityCVEFactWithProvenance("cve-two-digests", "CVE-2026-91914", "redhat", "RHSA-2026:91914", 7.8, "", "HIGH", "2026-05-31T12:00:00Z"),
		testutil.VulnerabilityAffectedPackageFactWithSource("affected-two-digests", "CVE-2026-91914", "redhat", "RHSA-2026:91914", packageID, "redhat", "openssl", "1:3.0.7-18.el9_2", "1:3.0.7-20.el9_2"),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-two-digests", "doc-two-digests", "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2", packageID, "1:3.0.7-18.el9_2"),
		testutil.SBOMAttachmentImpactFact("attachment-two-digests", "doc-two-digests", digestA),
		testutil.ContainerImageIdentityImpactFact("image-two-digests", digestA, testutil.RepositoryID),
		os,
	}
	for _, analyses := range [][]facts.Envelope{{analysisA, analysisB}, {analysisB, analysisA}} {
		input := append(slices.Clone(base), analyses...)
		findings := scevaluate.BuildSupplyChainImpactFindings(input)
		image := findingtest.SupplyChainImpactFindingForDigest(t, findings, digestA)
		if slices.Contains(image.EvidenceFactIDs, os.FactID) {
			t.Fatalf("conflicting scan digest joined OS evidence: %#v", image)
		}
	}
}

// TestSBOMSubjectConflictingOSRowsStayPartial checks every version from scans
// resolving the same image digest before one OS row can reinforce the SBOM.
func TestSBOMSubjectConflictingOSRowsStayPartial(t *testing.T) {
	t.Parallel()
	const (
		packageID = "pkg:rpm/redhat/openssl"
		digest    = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		sbomPURL  = "pkg:rpm/redhat/openssl@1:3.0.7-18.el9_2"
	)
	makeOS := func(id, scope, release string) facts.Envelope {
		os := testutil.OSPackageFact(id, scope, map[string]any{
			"distro": "redhat", "distro_version": "9.2", "package_manager": "rpm",
			"name": "openssl", "epoch": "1", "upstream_version": "3.0.7",
			"distro_release": release, "arch": "x86_64", "source_package": "openssl",
			"repository_class": "vendor", "vendor_advisory_source": "redhat",
			"installed_version_raw": "1:3.0.7-" + release,
			"purl":                  "pkg:rpm/redhat/openssl@1:3.0.7-" + release + "?arch=x86_64&distro=redhat-9.2",
		})
		os.GenerationID = "generation-" + scope
		return os
	}
	matching := makeOS("os-version-18", "scan-version-18", "18.el9_2")
	conflicting := makeOS("os-version-19", "scan-version-19", "19.el9_2")
	base := []facts.Envelope{
		testutil.VulnerabilityCVEFactWithProvenance("cve-os-rows", "CVE-2026-91914", "redhat", "RHSA-2026:91914", 7.8, "", "HIGH", "2026-05-31T12:00:00Z"),
		testutil.VulnerabilityAffectedPackageFactWithSource("affected-os-rows", "CVE-2026-91914", "redhat", "RHSA-2026:91914", packageID, "redhat", "openssl", "1:3.0.7-18.el9_2", "1:3.0.7-20.el9_2"),
		testutil.SBOMComponentImpactFactWithPackageIDVersion("component-os-rows", "doc-os-rows", sbomPURL, packageID, "1:3.0.7-18.el9_2"),
		testutil.SBOMAttachmentImpactFact("attachment-os-rows", "doc-os-rows", digest),
		testutil.ContainerImageIdentityImpactFact("image-os-rows", digest, testutil.RepositoryID),
	}
	for _, rows := range [][]facts.Envelope{{matching, conflicting}, {conflicting, matching}} {
		input := append(slices.Clone(base), rows...)
		for _, row := range rows {
			input = append(input, testutil.ScannerWorkerAnalysisFact(row.ScopeID, row.GenerationID, digest, "registry.example/os@"+digest))
		}
		got := findingtest.SupplyChainImpactFindingForDigest(t, scevaluate.BuildSupplyChainImpactFindings(input), digest)
		if got.Status != scfinding.SupplyChainImpactPossiblyAffected || got.MatchReason != scversion.SupplyChainVersionReasonSBOMVersionConflict ||
			got.ObservedVersion != "1:3.0.7-18.el9_2" || got.PURL != sbomPURL ||
			!slices.Contains(got.EvidenceFactIDs, matching.FactID) || !slices.Contains(got.EvidenceFactIDs, conflicting.FactID) ||
			!slices.Contains(got.MissingEvidence, scversion.SupplyChainMissingSBOMVersionConflict) {
			t.Fatalf("OS rows %q, %q produced %#v", rows[0].FactID, rows[1].FactID, got)
		}
	}
	equivalent := makeOS("os-version-18-again", "scan-version-18-again", "18.el9_2")
	input := append(slices.Clone(base), matching, equivalent)
	for _, row := range []facts.Envelope{matching, equivalent} {
		input = append(input, testutil.ScannerWorkerAnalysisFact(row.ScopeID, row.GenerationID, digest, "registry.example/os@"+digest))
	}
	got := findingtest.SupplyChainImpactFindingForDigest(t, scevaluate.BuildSupplyChainImpactFindings(input), digest)
	// The rpm list carries no release evidence (#9945), so the reinforced
	// subject reads possibly_affected rather than affected_exact.
	if got.Status != scfinding.SupplyChainImpactPossiblyAffected || got.MatchReason != scversion.SupplyChainVersionReasonOSReleaseUnverified ||
		!slices.Contains(got.EvidenceFactIDs, matching.FactID) ||
		!slices.Contains(got.EvidenceFactIDs, equivalent.FactID) {
		t.Fatalf("equivalent OS rows did not reinforce the subject: %#v", got)
	}
}
