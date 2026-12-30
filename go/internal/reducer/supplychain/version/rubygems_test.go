// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version_test

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func TestBuildSupplyChainImpactFindingsUsesRubyGemsLockfileVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-rails", "CVE-2026-6480", 7.5),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-rails",
			"CVE-2026-6480",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"7.1.4",
		),
		rubyGemsPackageConsumptionFactWithInstalledVersion(
			"consume-rails",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"~> 7.1",
			"7.1.3",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6480"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	if got.ObservedVersion != "7.1.3" {
		t.Fatalf("ObservedVersion = %q, want Bundler lockfile version 7.1.3", got.ObservedVersion)
	}
	if got.RequestedRange != "~> 7.1" {
		t.Fatalf("RequestedRange = %q, want Gemfile requested range ~> 7.1", got.RequestedRange)
	}
	if !reflect.DeepEqual(got.DependencyPath, []string{"rails"}) {
		t.Fatalf("DependencyPath = %#v, want rails", got.DependencyPath)
	}
	if got.DependencyDepth != 1 {
		t.Fatalf("DependencyDepth = %d, want 1", got.DependencyDepth)
	}
	if got.DirectDependency == nil || !*got.DirectDependency {
		t.Fatalf("DirectDependency = %#v, want true", got.DirectDependency)
	}
	if got.MatchReason != finding.SupplyChainVersionReasonRubyGemsAffectedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, finding.SupplyChainVersionReasonRubyGemsAffectedRange)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact RubyGems match", got.DetectionProfile)
	}
	findingtest.AssertSupplyChainReachability(
		t,
		got,
		finding.SupplyChainReachabilityReachable,
		"bundler",
		"bundler_dependency_path",
	)
}

func TestBuildSupplyChainImpactFindingsMarksRubyGemsFixedVersionKnownFixed(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-fixed-rails", "CVE-2026-6481", 7.5),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-fixed-rails",
			"CVE-2026-6481",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"7.1.4",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-fixed-rails",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"7.1.4",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6481"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactNotAffectedKnownFixed)
	if got.ObservedVersion != "7.1.4" {
		t.Fatalf("ObservedVersion = %q, want Bundler lockfile version 7.1.4", got.ObservedVersion)
	}
	if got.MatchReason != "rubygems_known_fixed" {
		t.Fatalf("MatchReason = %q, want rubygems_known_fixed", got.MatchReason)
	}
	if got.RuntimeReachability != "known_fixed" {
		t.Fatalf("RuntimeReachability = %q, want known_fixed", got.RuntimeReachability)
	}
}

func TestBuildSupplyChainImpactFindingsPrefersRubyGemsLockfileOverManifestRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-prefer-lockfile-rails", "CVE-2026-6483", 7.5),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-prefer-lockfile-rails",
			"CVE-2026-6483",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"7.1.4",
		),
		testutil.PackageConsumptionFactWithRange(
			"consume-manifest-rails",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"~> 7.1",
		),
		rubyGemsPackageConsumptionFactWithInstalledVersion(
			"consume-lockfile-rails",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"~> 7.1",
			"7.1.3",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6483"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "7.1.3" {
		t.Fatalf("ObservedVersion = %q, want Bundler lockfile installed version 7.1.3", got.ObservedVersion)
	}
	if got.RequestedRange != "~> 7.1" {
		t.Fatalf("RequestedRange = %q, want Gemfile requested range ~> 7.1", got.RequestedRange)
	}
	if got.MatchReason != "rubygems_affected_range" {
		t.Fatalf("MatchReason = %q, want rubygems_affected_range", got.MatchReason)
	}
}

func TestBuildSupplyChainImpactFindingsMatchesRubyGemsFourSegmentVersions(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-actionpack", "CVE-2026-6482", 7.5),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-actionpack",
			"CVE-2026-6482",
			"pkg:gem/actionpack",
			"rubygems",
			"actionpack",
			"6.1.7.7",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-actionpack",
			"pkg:gem/actionpack",
			testutil.RepositoryID,
			"6.1.7.6",
			[]string{"rails", "actionpack"},
			2,
			false,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6482"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != "rubygems_affected_range" {
		t.Fatalf("MatchReason = %q, want rubygems_affected_range", got.MatchReason)
	}
	if !reflect.DeepEqual(got.DependencyPath, []string{"rails", "actionpack"}) {
		t.Fatalf("DependencyPath = %#v, want rails -> actionpack", got.DependencyPath)
	}
	if got.DirectDependency == nil || *got.DirectDependency {
		t.Fatalf("DirectDependency = %#v, want false for transitive Bundler chain", got.DirectDependency)
	}
}

func TestBuildSupplyChainImpactFindingsFailsClosedForMalformedRubyGemsInstalledVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-malformed-rubygems-installed", "CVE-2026-6484", 7.5),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-malformed-rubygems-installed",
			"CVE-2026-6484",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"7.1.4",
		),
		rubyGemsPackageConsumptionFactWithInstalledVersion(
			"consume-malformed-rubygems-installed",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"~> 7.1",
			"1a.0",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6484"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.MatchReason != scversion.SupplyChainVersionReasonMalformedInstalled {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, scversion.SupplyChainVersionReasonMalformedInstalled)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, scversion.SupplyChainMissingMalformedInstalled)
}

func TestBuildSupplyChainImpactFindingsFailsClosedForMalformedRubyGemsAdvisoryRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-malformed-rubygems-range", "CVE-2026-6485", 7.5),
		testutil.VulnerabilityAffectedPackageMalformedRangeFact(
			"affected-malformed-rubygems-range",
			"CVE-2026-6485",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"not-a-version",
			"7.1.4",
		),
		rubyGemsPackageConsumptionFactWithInstalledVersion(
			"consume-malformed-rubygems-range",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"~> 7.1",
			"7.1.3",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-6485"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.MatchReason != scversion.SupplyChainVersionReasonMalformedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, scversion.SupplyChainVersionReasonMalformedRange)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, scversion.SupplyChainMissingMalformedRange)
}

func TestCompareRubyGemsVersionAcceptsHyphenPrerelease(t *testing.T) {
	t.Parallel()

	cmp, ok := scversion.CompareRubyGemsVersion("1.0-rc1", "1.0")
	if !ok {
		t.Fatal("compareRubyGemsVersion valid = false, want true for RubyGems hyphen prerelease")
	}
	if cmp >= 0 {
		t.Fatalf("compareRubyGemsVersion(1.0-rc1, 1.0) = %d, want prerelease below release", cmp)
	}
}

func TestCompareRubyGemsVersionCanonicalizesPrereleaseZeroSegments(t *testing.T) {
	t.Parallel()

	cmp, ok := scversion.CompareRubyGemsVersion("1.0.a", "1.a")
	if !ok {
		t.Fatal("compareRubyGemsVersion valid = false, want true for RubyGems prerelease")
	}
	if cmp != 0 {
		t.Fatalf("compareRubyGemsVersion(1.0.a, 1.a) = %d, want canonical equivalence", cmp)
	}
}

func TestCompareRubyGemsVersionRejectsNonGemVersionSyntax(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"v1.0", "a1.0", "1a.0"} {
		if _, ok := scversion.CompareRubyGemsVersion(version, "1.0"); ok {
			t.Fatalf("compareRubyGemsVersion(%q, 1.0) valid = true, want false", version)
		}
	}
}

func rubyGemsPackageConsumptionFactWithInstalledVersion(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
	installedVersion string,
	dependencyPath []string,
	dependencyDepth int,
	directDependency bool,
) facts.Envelope {
	envelope := testutil.PackageConsumptionFactWithChain(
		factID,
		packageID,
		repositoryID,
		dependencyRange,
		dependencyPath,
		dependencyDepth,
		directDependency,
	)
	envelope.Payload["installed_version"] = installedVersion
	envelope.Payload["lockfile"] = true
	return envelope
}
