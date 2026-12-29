// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

var benchmarkDetectionProfile DetectionProfile

func BenchmarkClassifySupplyChainImpactDetectionProfile(b *testing.B) {
	tests := []struct {
		name    string
		finding SupplyChainImpactFinding
	}{
		{
			name: "rpm exact affected",
			finding: SupplyChainImpactFinding{
				Status:          SupplyChainImpactAffectedExact,
				ObservedVersion: "1.2.3",
				MatchReason:     scfinding.SupplyChainVersionReasonRPMExactAffected,
			},
		},
		{
			name: "dpkg exact affected",
			finding: SupplyChainImpactFinding{
				Status:          SupplyChainImpactAffectedExact,
				ObservedVersion: "1.2.3",
				MatchReason:     scfinding.SupplyChainVersionReasonDPKGExactAffected,
			},
		},
	}
	for _, test := range tests {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			var got DetectionProfile
			for b.Loop() {
				got = scfinding.ClassifySupplyChainImpactDetectionProfile(test.finding)
			}
			benchmarkDetectionProfile = got
		})
	}
}

func BenchmarkEvaluateOSPackageVersionMatchAndClassify(b *testing.B) {
	tests := []struct {
		name         string
		observed     string
		fixedVersion string
		packages     []supplychainmodel.AffectedPackage
		compare      version.VersionCompareFunc
	}{
		{
			name:         "dpkg exact affected",
			observed:     "3.0.11-1~deb12u2",
			fixedVersion: "3.0.11-1~deb12u3",
			// ReleaseLine is the verified release evidence a join grants
			// (#9945); without it this row measures the unverified read.
			packages: []supplychainmodel.AffectedPackage{{
				AffectedVersions: []string{"3.0.11-1~deb12u2"},
				ReleaseLine:      "debian:12",
			}},
			compare: version.CompareDPKGVersion,
		},
		{
			name:         "dpkg exact known fixed",
			observed:     "3.0.11-1~deb12u3",
			fixedVersion: "3.0.11-1~deb12u3",
			compare:      version.CompareDPKGVersion,
		},
	}
	for _, test := range tests {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			var got DetectionProfile
			for b.Loop() {
				decision := version.EvaluateOSPackageVersionMatch(
					test.observed,
					test.fixedVersion,
					test.packages,
					scfinding.SupplyChainVersionReasonDPKGExactAffected,
					scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
					scfinding.SupplyChainVersionReasonDPKGAffectedRange,
					version.SupplyChainVersionReasonDPKGKnownFixed,
					test.compare,
				)
				got = scfinding.ClassifySupplyChainImpactDetectionProfile(SupplyChainImpactFinding{
					Status:          decision.Status,
					ObservedVersion: test.observed,
					MatchReason:     decision.Reason,
				})
			}
			benchmarkDetectionProfile = got
		})
	}
}

func TestSupplyChainImpactExactLockfileQualifiesForPreciseProfile(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9001", 9.8),
		vulnerabilityAffectedPackageFact("affected-1", "CVE-2026-9001", testImpactPackageID, "npm", "example", "1.2.3", "1.3.0"),
		packageConsumptionFactWithRange("consume-1", testImpactPackageID, testImpactRepositoryID, "1.2.3"),
	})

	got := supplyChainImpactFindingsByCVE(findings)["CVE-2026-9001"]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.DetectionProfile != DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want %q for exact installed-version anchor", got.DetectionProfile, DetectionProfilePrecise)
	}
	if got.MatchReason == "" {
		t.Fatal("MatchReason = blank, want a documented precise match reason")
	}
}

func TestSupplyChainImpactRangeOnlyManifestIsComprehensiveOnly(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9002", 5.3),
		vulnerabilityAffectedPackageRangeFact(
			"affected-1",
			"CVE-2026-9002",
			"pkg:npm/vite",
			"npm",
			"vite",
			"6.4.2",
		),
		packageConsumptionFactWithRange("consume-1", "pkg:npm/vite", testImpactRepositoryID, "^5.4.11"),
	})

	got := supplyChainImpactFindingsByCVE(findings)["CVE-2026-9002"]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactPossiblyAffected)
	if got.DetectionProfile != DetectionProfileComprehensive {
		t.Fatalf("DetectionProfile = %q, want %q for range-only manifest evidence", got.DetectionProfile, DetectionProfileComprehensive)
	}
	if got.MatchReason != version.SupplyChainVersionReasonRangeOnlyManifest {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, version.SupplyChainVersionReasonRangeOnlyManifest)
	}
	if len(got.MissingEvidence) == 0 {
		t.Fatalf("MissingEvidence = empty, want explicit reason for range-only manifest")
	}
}

func TestSupplyChainImpactProviderOnlyAlertEmitsNoImpactFinding(t *testing.T) {
	t.Parallel()

	// A provider-only security alert (no owned package, SBOM, or image
	// evidence) is not promoted into a vulnerability impact finding under
	// any detection profile. Provider alert state is reconciled separately,
	// not collapsed into Eshu impact truth.
	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9003", 7.5),
		vulnerabilityAffectedPackageFact(
			"affected-1",
			"CVE-2026-9003",
			"pkg:npm/provider-only",
			"npm",
			"provider-only",
			"1.0.0",
			"1.0.1",
		),
	})

	if len(findings) != 0 {
		t.Fatalf("len(findings) = %d, want 0 when only provider/advisory evidence exists: %#v", len(findings), findings)
	}
}

func TestSupplyChainImpactSBOMOutsideRangeIsComprehensiveOnly(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9004", 8.0),
		vulnerabilityAffectedPackageFact("affected-1", "CVE-2026-9004", testImpactPackageID, "npm", "example", "9.9.9", "10.0.0"),
		sbomComponentImpactFact("component-1", "doc-1", testImpactPURL),
		sbomAttachmentImpactFact("attachment-1", "doc-1", testImpactSubjectDigest),
		containerImageIdentityImpactFact("image-1", testImpactSubjectDigest, testImpactRepositoryID),
	})

	got := supplyChainImpactFindingsByCVE(findings)["CVE-2026-9004"]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactPossiblyAffected)
	if got.DetectionProfile != DetectionProfileComprehensive {
		t.Fatalf("DetectionProfile = %q, want %q for SBOM path outside the advisory version range", got.DetectionProfile, DetectionProfileComprehensive)
	}
	if got.SubjectDigest != testImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, testImpactSubjectDigest)
	}
}

func TestSupplyChainImpactMissingVersionIsComprehensiveOnly(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9005", 7.0),
		vulnerabilityAffectedPackageFact("affected-1", "CVE-2026-9005", testImpactPackageID, "npm", "example", "", "1.3.0"),
		packageConsumptionFactWithRange("consume-1", testImpactPackageID, testImpactRepositoryID, "1.2.3"),
	})

	got := supplyChainImpactFindingsByCVE(findings)["CVE-2026-9005"]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactPossiblyAffected)
	if got.DetectionProfile != DetectionProfileComprehensive {
		t.Fatalf("DetectionProfile = %q, want %q when advisory has no affected-version proof", got.DetectionProfile, DetectionProfileComprehensive)
	}
	if !containsMissingReason(got.MissingEvidence, "package version evidence missing") &&
		!containsMissingReason(got.MissingEvidence, "deployment exposure evidence missing") {
		t.Fatalf("MissingEvidence = %#v, want explicit missing-version reason", got.MissingEvidence)
	}
}

func TestSupplyChainImpactKnownFixedQualifiesForPreciseProfile(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-1", "CVE-2026-9006", 9.8),
		vulnerabilityAffectedPackageFact("affected-1", "CVE-2026-9006", testImpactPackageID, "npm", "example", "1.2.3", "1.3.0"),
		packageConsumptionFactWithRange("consume-1", testImpactPackageID, testImpactRepositoryID, "1.3.0"),
	})

	got := supplyChainImpactFindingsByCVE(findings)["CVE-2026-9006"]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactNotAffectedKnownFixed)
	if got.DetectionProfile != DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want %q for known-fixed exact version anchor", got.DetectionProfile, DetectionProfilePrecise)
	}
}

func TestSupplyChainImpactExactOSPackageReasonsQualifyForPreciseProfile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		observedVersion       string
		fixedVersion          string
		affectedVersions      []string
		affectedReason        string
		knownFixedReason      string
		rangeAffectedReason   string
		rangeKnownFixedReason string
		compare               version.VersionCompareFunc
		wantStatus            SupplyChainImpactStatus
		wantReason            string
	}{
		{
			name:                  "dpkg affected",
			observedVersion:       "3.0.11-1~deb12u2",
			fixedVersion:          "3.0.11-1~deb12u3",
			affectedVersions:      []string{"3.0.11-1~deb12u2"},
			affectedReason:        scfinding.SupplyChainVersionReasonDPKGExactAffected,
			knownFixedReason:      scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
			rangeAffectedReason:   scfinding.SupplyChainVersionReasonDPKGAffectedRange,
			rangeKnownFixedReason: version.SupplyChainVersionReasonDPKGKnownFixed,
			compare:               version.CompareDPKGVersion,
			wantStatus:            SupplyChainImpactAffectedExact,
			wantReason:            scfinding.SupplyChainVersionReasonDPKGExactAffected,
		},
		{
			name:                  "dpkg known fixed",
			observedVersion:       "3.0.11-1~deb12u3",
			fixedVersion:          "3.0.11-1~deb12u3",
			affectedReason:        scfinding.SupplyChainVersionReasonDPKGExactAffected,
			knownFixedReason:      scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
			rangeAffectedReason:   scfinding.SupplyChainVersionReasonDPKGAffectedRange,
			rangeKnownFixedReason: version.SupplyChainVersionReasonDPKGKnownFixed,
			compare:               version.CompareDPKGVersion,
			wantStatus:            SupplyChainImpactNotAffectedKnownFixed,
			wantReason:            scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
		},
		{
			name:                  "apk affected",
			observedVersion:       "3.1.4-r5",
			fixedVersion:          "3.1.4-r6",
			affectedVersions:      []string{"3.1.4-r5"},
			affectedReason:        scfinding.SupplyChainVersionReasonAPKExactAffected,
			knownFixedReason:      scfinding.SupplyChainVersionReasonAPKExactKnownFixed,
			rangeAffectedReason:   scfinding.SupplyChainVersionReasonAPKAffectedRange,
			rangeKnownFixedReason: version.SupplyChainVersionReasonAPKKnownFixed,
			compare:               version.CompareAPKVersion,
			wantStatus:            SupplyChainImpactAffectedExact,
			wantReason:            scfinding.SupplyChainVersionReasonAPKExactAffected,
		},
		{
			name:                  "apk known fixed",
			observedVersion:       "3.1.4-r6",
			fixedVersion:          "3.1.4-r6",
			affectedReason:        scfinding.SupplyChainVersionReasonAPKExactAffected,
			knownFixedReason:      scfinding.SupplyChainVersionReasonAPKExactKnownFixed,
			rangeAffectedReason:   scfinding.SupplyChainVersionReasonAPKAffectedRange,
			rangeKnownFixedReason: version.SupplyChainVersionReasonAPKKnownFixed,
			compare:               version.CompareAPKVersion,
			wantStatus:            SupplyChainImpactNotAffectedKnownFixed,
			wantReason:            scfinding.SupplyChainVersionReasonAPKExactKnownFixed,
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			decision := version.EvaluateOSPackageVersionMatch(
				test.observedVersion,
				test.fixedVersion,
				[]supplychainmodel.AffectedPackage{{AffectedVersions: test.affectedVersions, ReleaseLine: "verified:line"}},
				test.affectedReason,
				test.knownFixedReason,
				test.rangeAffectedReason,
				test.rangeKnownFixedReason,
				test.compare,
			)
			if decision.Status != test.wantStatus {
				t.Fatalf("Status = %q, want %q", decision.Status, test.wantStatus)
			}
			if decision.Reason != test.wantReason {
				t.Fatalf("Reason = %q, want %q", decision.Reason, test.wantReason)
			}
			got := scfinding.ClassifySupplyChainImpactDetectionProfile(SupplyChainImpactFinding{
				Status:          decision.Status,
				ObservedVersion: test.observedVersion,
				MatchReason:     decision.Reason,
			})
			if got != DetectionProfilePrecise {
				t.Fatalf(
					"classifySupplyChainImpactDetectionProfile() = %q, want %q for %q",
					got,
					DetectionProfilePrecise,
					decision.Reason,
				)
			}
		})
	}
}

func TestSupplyChainImpactProductDerivedIsComprehensiveOnly(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-product", "CVE-2026-9007", 8.6),
		vulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-9007",
			testImpactProductCriteria,
			testImpactMatchCriteriaID,
			true,
		),
		sbomComponentCPEImpactFact("component-1", "doc-1", testImpactProductCriteria),
		sbomAttachmentImpactFact("attachment-1", "doc-1", testImpactSubjectDigest),
		containerImageIdentityImpactFact("image-1", testImpactSubjectDigest, testImpactRepositoryID),
	})

	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	got := findings[0]
	if got.DetectionProfile != DetectionProfileComprehensive {
		t.Fatalf("DetectionProfile = %q, want %q for CPE/product derived evidence", got.DetectionProfile, DetectionProfileComprehensive)
	}
}

func TestSupplyChainImpactProfileSerializedInPayload(t *testing.T) {
	t.Parallel()

	finding := SupplyChainImpactFinding{
		CVEID:            "CVE-2026-9100",
		PackageID:        testImpactPackageID,
		Status:           SupplyChainImpactAffectedExact,
		Confidence:       "exact",
		ObservedVersion:  "1.2.3",
		MatchReason:      scfinding.SupplyChainVersionReasonNPMSemverAffectedRange,
		DetectionProfile: DetectionProfilePrecise,
		RepositoryID:     testImpactRepositoryID,
	}
	write := SupplyChainImpactWrite{ScopeID: "scope-1", GenerationID: "generation-1"}
	payload := writer.SupplyChainImpactPayload(write, finding)
	if got, want := payload["detection_profile"], string(DetectionProfilePrecise); got != want {
		t.Fatalf("detection_profile = %#v, want %#v", got, want)
	}
}

func TestSupplyChainImpactRangeAndGoSemverProfileClassification(t *testing.T) {
	t.Parallel()

	apkPkg := []supplychainmodel.AffectedPackage{{
		Source: "osv", Ecosystem: "alpine", ReleaseLine: "alpine:3.19",
		AffectedRanges: []supplychainmodel.AffectedRange{{
			Kind: "ECOSYSTEM", Releases: []string{"alpine:3.19"},
			Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "3.1.4-r6"}},
		}},
	}}
	dpkgPkg := []supplychainmodel.AffectedPackage{{
		Source: "osv", Ecosystem: "debian", ReleaseLine: "debian:12",
		AffectedRanges: []supplychainmodel.AffectedRange{{
			Kind: "ECOSYSTEM", Releases: []string{"debian:12"},
			Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "3.0.11-1~deb12u3"}},
		}},
	}}
	goPkg := []supplychainmodel.AffectedPackage{{
		Source: "osv", Ecosystem: "go",
		AffectedRanges: []supplychainmodel.AffectedRange{{
			Kind: "SEMVER", Events: []supplychainmodel.AffectedRangeEvent{{Introduced: "0"}, {Fixed: "0.3.8"}},
		}},
	}}
	apkDecision := func(obs string) version.SupplyChainVersionMatchDecision {
		return version.EvaluateOSPackageVersionMatch(obs, "3.1.4-r6", apkPkg,
			scfinding.SupplyChainVersionReasonAPKExactAffected, scfinding.SupplyChainVersionReasonAPKExactKnownFixed,
			scfinding.SupplyChainVersionReasonAPKAffectedRange, version.SupplyChainVersionReasonAPKKnownFixed, version.CompareAPKVersion)
	}
	dpkgDecision := func(obs string) version.SupplyChainVersionMatchDecision {
		return version.EvaluateOSPackageVersionMatch(obs, "3.0.11-1~deb12u3", dpkgPkg,
			scfinding.SupplyChainVersionReasonDPKGExactAffected, scfinding.SupplyChainVersionReasonDPKGExactKnownFixed,
			scfinding.SupplyChainVersionReasonDPKGAffectedRange, version.SupplyChainVersionReasonDPKGKnownFixed, version.CompareDPKGVersion)
	}

	tests := []struct {
		name        string
		observed    string
		decision    version.SupplyChainVersionMatchDecision
		wantStatus  SupplyChainImpactStatus
		wantReason  string
		wantProfile DetectionProfile
	}{
		{"apk_affected_range", "3.1.4-r5", apkDecision("3.1.4-r5"), SupplyChainImpactAffectedExact, scfinding.SupplyChainVersionReasonAPKAffectedRange, DetectionProfilePrecise},
		{"dpkg_affected_range", "3.0.11-1~deb12u2", dpkgDecision("3.0.11-1~deb12u2"), SupplyChainImpactAffectedExact, scfinding.SupplyChainVersionReasonDPKGAffectedRange, DetectionProfilePrecise},
		{"go_semver_affected_range", "v0.3.7", version.EvaluateGoSemverMatch("v0.3.7", "0.3.8", goPkg), SupplyChainImpactAffectedExact, scfinding.SupplyChainVersionReasonGoSemverAffectedRange, DetectionProfilePrecise},
		{"go_semver_known_fixed", "v0.3.8", version.EvaluateGoSemverMatch("v0.3.8", "0.3.8", goPkg), SupplyChainImpactNotAffectedKnownFixed, scfinding.SupplyChainVersionReasonGoSemverKnownFixed, DetectionProfilePrecise},
		{"apk_known_fixed_comprehensive", "3.1.4-r7", apkDecision("3.1.4-r7"), SupplyChainImpactNotAffectedKnownFixed, version.SupplyChainVersionReasonAPKKnownFixed, DetectionProfileComprehensive},
		{"dpkg_known_fixed_comprehensive", "3.0.11-1~deb12u4", dpkgDecision("3.0.11-1~deb12u4"), SupplyChainImpactNotAffectedKnownFixed, version.SupplyChainVersionReasonDPKGKnownFixed, DetectionProfileComprehensive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.decision.Status != tc.wantStatus || tc.decision.Reason != tc.wantReason {
				t.Fatalf("decision = (%q, %q), want (%q, %q)", tc.decision.Status, tc.decision.Reason, tc.wantStatus, tc.wantReason)
			}
			got := scfinding.ClassifySupplyChainImpactDetectionProfile(SupplyChainImpactFinding{
				Status: tc.decision.Status, ObservedVersion: tc.observed, MatchReason: tc.decision.Reason,
			})
			if got != tc.wantProfile {
				t.Fatalf("DetectionProfile = %q, want %q for (%q, %q)", got, tc.wantProfile, tc.decision.Status, tc.decision.Reason)
			}
		})
	}
	for _, reason := range []string{version.SupplyChainVersionReasonOSReleaseUnverified, "unknown_match_reason"} {
		got := scfinding.ClassifySupplyChainImpactDetectionProfile(SupplyChainImpactFinding{
			Status: SupplyChainImpactAffectedExact, ObservedVersion: "1.2.3", MatchReason: reason,
		})
		if got != DetectionProfileComprehensive {
			t.Fatalf("DetectionProfile(%q) = %q, want comprehensive for non-allowlisted reason", reason, got)
		}
	}
}

func containsMissingReason(missing []string, want string) bool {
	for _, reason := range missing {
		if strings.Contains(reason, want) {
			return true
		}
	}
	return false
}
