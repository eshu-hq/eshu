// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestBuildSupplyChainImpactFindingsExplainsNPMSemverRangeMatch(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-npm", "CVE-2026-59001", 8.8),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-npm",
			"CVE-2026-59001",
			"pkg:npm/example",
			"npm",
			"example",
			"2.0.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-npm", "pkg:npm/example", testutil.RepositoryID, "1.2.3+build.7"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59001"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "1.2.3+build.7" {
		t.Fatalf("ObservedVersion = %q, want exact installed npm version", got.ObservedVersion)
	}
	if got.RequestedRange != "1.2.3+build.7" {
		t.Fatalf("RequestedRange = %q, want original manifest range", got.RequestedRange)
	}
	if got.FixedVersion != "2.0.0" {
		t.Fatalf("FixedVersion = %q, want advisory fixed version", got.FixedVersion)
	}
	if got.MatchReason != "npm_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want npm_semver_affected_range", got.MatchReason)
	}
}

func TestBuildSupplyChainImpactFindingsExplainsMavenRangeAndFixedVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-maven-affected", "CVE-2026-59002", 7.7),
		testutil.VulnerabilityAffectedPackageMavenRangeFact(
			"affected-maven",
			"CVE-2026-59002",
			"pkg:maven/org.apache.maven/maven-core",
			"[3.8.0,3.9.9)",
			"3.9.9",
		),
		testutil.PackageConsumptionFactWithRange(
			"consume-maven",
			"pkg:maven/org.apache.maven/maven-core",
			testutil.RepositoryID,
			"3.9.8",
		),

		testutil.VulnerabilityCVEFact("cve-maven-fixed", "CVE-2026-59003", 7.7),
		testutil.VulnerabilityAffectedPackageMavenRangeFact(
			"affected-maven-fixed",
			"CVE-2026-59003",
			"pkg:maven/org.apache.maven/maven-resolver",
			"[3.8.0,3.9.9)",
			"3.9.9",
		),
		testutil.PackageConsumptionFactWithRange(
			"consume-maven-fixed",
			"pkg:maven/org.apache.maven/maven-resolver",
			testutil.RepositoryID,
			"3.9.9",
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)
	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-59002"], finding.SupplyChainImpactAffectedExact)
	if got["CVE-2026-59002"].MatchReason != "maven_range_match" {
		t.Fatalf("affected MatchReason = %q, want maven_range_match", got["CVE-2026-59002"].MatchReason)
	}
	if got["CVE-2026-59002"].RequestedRange != "3.9.8" {
		t.Fatalf("affected RequestedRange = %q, want 3.9.8", got["CVE-2026-59002"].RequestedRange)
	}

	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-59003"], finding.SupplyChainImpactNotAffectedKnownFixed)
	if got["CVE-2026-59003"].MatchReason != "maven_known_fixed" {
		t.Fatalf("fixed MatchReason = %q, want maven_known_fixed", got["CVE-2026-59003"].MatchReason)
	}
	if got["CVE-2026-59003"].FixedVersion != "3.9.9" {
		t.Fatalf("fixed FixedVersion = %q, want 3.9.9", got["CVE-2026-59003"].FixedVersion)
	}
}

func TestBuildSupplyChainImpactFindingsExplainsNuGetLockfileExactVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget", "CVE-2026-59010", 8.1),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-nuget",
			"CVE-2026-59010",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"13.0.4",
		),
		testutil.NuGetLockfileConsumptionFactWithChain(
			"consume-nuget",
			"pkg:nuget/newtonsoft.json",
			testutil.RepositoryID,
			"13.0.3",
			[]string{"Newtonsoft.Json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59010"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "13.0.3" {
		t.Fatalf("ObservedVersion = %q, want exact NuGet lockfile version", got.ObservedVersion)
	}
	if got.MatchReason != "nuget_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want nuget_semver_affected_range", got.MatchReason)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact NuGet lockfile match", got.DetectionProfile)
	}
}

func TestBuildSupplyChainImpactFindingsExplainsHexLockfileExactVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-hex", "CVE-2026-1093", 8.4),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-hex",
			"CVE-2026-1093",
			"pkg:hex/phoenix_html",
			"hex",
			"phoenix_html",
			"4.2.2",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-hex",
			"pkg:hex/phoenix_html",
			testutil.RepositoryID,
			"4.2.1",
			[]string{"phoenix_html"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1093"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "4.2.1" {
		t.Fatalf("ObservedVersion = %q, want exact Hex lockfile version", got.ObservedVersion)
	}
	if got.MatchReason != "hex_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want hex_semver_affected_range", got.MatchReason)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact Hex lockfile match", got.DetectionProfile)
	}
}

func TestBuildSupplyChainImpactFindingsMarksHexLockfileKnownFixed(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-hex-fixed", "CVE-2026-1094", 8.4),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-hex-fixed",
			"CVE-2026-1094",
			"pkg:hex/jason",
			"hex",
			"jason",
			"1.4.3",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-hex-fixed",
			"pkg:hex/jason",
			testutil.RepositoryID,
			"1.4.3",
			[]string{"jason"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-1094"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactNotAffectedKnownFixed)
	if got.MatchReason != "hex_semver_known_fixed" {
		t.Fatalf("MatchReason = %q, want hex_semver_known_fixed", got.MatchReason)
	}
	if got.FixedVersion != "1.4.3" {
		t.Fatalf("FixedVersion = %q, want first fixed Hex version", got.FixedVersion)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for known-fixed Hex lockfile match", got.DetectionProfile)
	}
}

func TestEvaluateNuGetSemverMatchAcceptsShortLockfileVersion(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"nuget",
		"13.0",
		"",
		"",
		[]supplychainmodel.AffectedPackage{
			{
				AffectedRanges: []supplychainmodel.AffectedRange{
					{
						Kind: "SEMVER",
						Events: []supplychainmodel.AffectedRangeEvent{
							{Introduced: "0"},
							{Fixed: "13.0.1"},
						},
					},
				},
			},
		},
	)

	if decision.Status != finding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected exact for normalized short NuGet version", decision.Status)
	}
	if decision.Reason != finding.SupplyChainVersionReasonNuGetSemverAffectedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, finding.SupplyChainVersionReasonNuGetSemverAffectedRange)
	}
}

func TestEvaluateNuGetSemverMatchAcceptsFourSegmentRevision(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"nuget",
		"1.2.3.4",
		"",
		"",
		[]supplychainmodel.AffectedPackage{
			{
				AffectedRanges: []supplychainmodel.AffectedRange{
					{
						Kind: "SEMVER",
						Events: []supplychainmodel.AffectedRangeEvent{
							{Introduced: "1.2.3.3"},
							{Fixed: "1.2.3.5"},
						},
					},
				},
			},
		},
	)

	if decision.Status != finding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected exact for NuGet revision version", decision.Status)
	}
	if decision.Reason != finding.SupplyChainVersionReasonNuGetSemverAffectedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, finding.SupplyChainVersionReasonNuGetSemverAffectedRange)
	}
}

func TestBuildSupplyChainImpactFindingsFailsClosedForUnsupportedAndMalformedRanges(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-unsupported", "CVE-2026-59004", 6.1),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-unsupported",
			"CVE-2026-59004",
			"pkg:unsupported/example",
			"unsupported",
			"example",
			"1.0.0",
			"1.1.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-unsupported", "pkg:unsupported/example", testutil.RepositoryID, "2.0.0"),

		testutil.VulnerabilityCVEFact("cve-malformed", "CVE-2026-59005", 6.1),
		testutil.VulnerabilityAffectedPackageMalformedRangeFact(
			"affected-malformed",
			"CVE-2026-59005",
			"pkg:npm/malformed",
			"npm",
			"malformed",
			"not-a-version",
			"2.0.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-malformed", "pkg:npm/malformed", testutil.RepositoryID, "1.0.0"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)
	if _, ok := got["CVE-2026-59004"]; ok {
		t.Fatalf("unsupported ecosystem emitted finding %#v, want no user-facing impact finding", got["CVE-2026-59004"])
	}

	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-59005"], finding.SupplyChainImpactPossiblyAffected)
	if got["CVE-2026-59005"].MatchReason != "malformed_advisory_range" {
		t.Fatalf("malformed MatchReason = %q, want malformed_advisory_range", got["CVE-2026-59005"].MatchReason)
	}
	testutil.AssertContainsString(t, got["CVE-2026-59005"].MissingEvidence, "advisory version range malformed")
}

func TestBuildSupplyChainImpactFindingsReportsMalformedInstalledVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-bad-installed", "CVE-2026-59008", 6.1),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-bad-installed",
			"CVE-2026-59008",
			"pkg:npm/bad-installed",
			"npm",
			"bad-installed",
			"2.0.0",
		),
		testutil.PackageConsumptionFactWithRange(
			"consume-bad-installed",
			"pkg:npm/bad-installed",
			testutil.RepositoryID,
			"not-a-version",
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59008"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.MatchReason != "installed_version_malformed" {
		t.Fatalf("MatchReason = %q, want installed_version_malformed", got.MatchReason)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "installed package version malformed")
}

func TestBuildSupplyChainImpactFindingsKeepsRangeOnlyManifestSeparate(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-range-only", "CVE-2026-59006", 5.3),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-range-only",
			"CVE-2026-59006",
			"pkg:npm/vite",
			"npm",
			"vite",
			"6.4.2",
		),
		testutil.PackageConsumptionFactWithRange("consume-range-only", "pkg:npm/vite", testutil.RepositoryID, "^5.4.11"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59006"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want blank for range-only manifest", got.ObservedVersion)
	}
	if got.RequestedRange != "^5.4.11" {
		t.Fatalf("RequestedRange = %q, want ^5.4.11", got.RequestedRange)
	}
	if got.MatchReason != "range_only_manifest" {
		t.Fatalf("MatchReason = %q, want range_only_manifest", got.MatchReason)
	}
}

func TestBuildSupplyChainImpactFindingsSupportsGitLabNotEqualRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-not-equal", "CVE-2026-59009", 7.2),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-not-equal",
			"CVE-2026-59009",
			"pkg:npm/not-equal",
			"npm",
			"not-equal",
			"!=1.2.3 <2.0.0",
			"2.0.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-not-equal", "pkg:npm/not-equal", testutil.RepositoryID, "1.2.4"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59009"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != "npm_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want npm_semver_affected_range", got.MatchReason)
	}
}

func TestBuildSupplyChainImpactFindingsMatchesSecondVulnerableRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-multi-range", "CVE-2026-59007", 7.2),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-old-range",
			"CVE-2026-59007",
			"pkg:npm/multi-range",
			"npm",
			"multi-range",
			"1.3.0",
		),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-current-range",
			"CVE-2026-59007",
			"pkg:npm/multi-range",
			"npm",
			"multi-range",
			"2.0.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-multi-range", "pkg:npm/multi-range", testutil.RepositoryID, "1.4.0"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59007"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != "npm_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want npm_semver_affected_range", got.MatchReason)
	}
}

func TestComparatorRangeContainsExcludesNotEqualVersion(t *testing.T) {
	t.Parallel()

	got, valid := version.ComparatorRangeContains("!=1.2.3 <2.0.0", "1.2.3", version.CompareOSVSemver)
	if !valid {
		t.Fatal("comparatorRangeContains valid = false, want true for supported != operator")
	}
	if got {
		t.Fatal("comparatorRangeContains matched excluded version 1.2.3")
	}
}

func TestMavenVersionCompareFollowsQualifierOrdering(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		left  string
		right string
		want  int
	}{
		{name: "alpha release is before final release", left: "1.0.0-alpha", right: "1.0.0", want: -1},
		{name: "case insensitive qualifier", left: "1.0-ALPHA1", right: "1.0-alpha1", want: 0},
		{name: "numeric qualifier ordering", left: "1.0-foo2", right: "1.0-foo10", want: -1},
		{name: "service pack after release", left: "1-sp", right: "1", want: 1},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, valid := version.CompareMavenVersion(tc.left, tc.right)
			if !valid {
				t.Fatalf("compareMavenVersion(%q, %q) valid = false", tc.left, tc.right)
			}
			if testutil.CompareSign(got) != tc.want {
				t.Fatalf("compareMavenVersion(%q, %q) = %d, want sign %d", tc.left, tc.right, got, tc.want)
			}
		})
	}
}

// vulnerabilityAffectedPackageMavenRangeFact, vulnerabilityAffectedPackageMalformedRangeFact,
// vulnerabilityAffectedPackageRawRangeFact, assertContainsString, and
// compareSign live in version_match_helpers_test.go
// (split out to keep this file under the repo's 500-line cap).
