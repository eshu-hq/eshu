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

func TestBuildSupplyChainImpactFindingsMatchesPyPISpecifierSets(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-pypi", "CVE-2026-59011", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-pypi",
			"CVE-2026-59011",
			"pkg:pypi/django",
			"pypi",
			"django",
			">=1!4.2, <1!4.3, !=1!4.2.5",
			"1!4.3",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-pypi",
			"pkg:pypi/django",
			testutil.RepositoryID,
			"1!4.2.6+local.1",
			[]string{"django"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59011"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != "pypi_pep440_affected_range" {
		t.Fatalf("MatchReason = %q, want pypi_pep440_affected_range", got.MatchReason)
	}
	if got.ObservedVersion != "1!4.2.6+local.1" {
		t.Fatalf("ObservedVersion = %q, want PEP 440 epoch/local version", got.ObservedVersion)
	}
	if got.FixedVersion != "1!4.3" {
		t.Fatalf("FixedVersion = %q, want advisory fixed version", got.FixedVersion)
	}
}

func TestEvaluatePyPIMatchHandlesCompatibleReleaseAndPrerelease(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"pypi",
		"2.2.0rc1",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: "~=2.2.0rc1"}},
	)

	if decision.Status != finding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected exact for compatible prerelease", decision.Status)
	}
	if decision.Reason != "pypi_pep440_affected_range" {
		t.Fatalf("Reason = %q, want pypi_pep440_affected_range", decision.Reason)
	}
}

func TestEvaluatePyPIMatchHandlesEpochCompatibleReleaseWithWhitespace(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"pypi",
		"1!4.2.1",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: "~= 1!4.2, != 1!4.2.5"}},
	)

	if decision.Status != finding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected exact for epoch compatible release", decision.Status)
	}
	if decision.Reason != finding.SupplyChainVersionReasonPyPIPep440AffectedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, finding.SupplyChainVersionReasonPyPIPep440AffectedRange)
	}
}

func TestEvaluatePyPIMatchFailsClosedForSingleSegmentCompatibleRelease(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"pypi",
		"1.2.0",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: "~=1"}},
	)

	if decision.Status != finding.SupplyChainImpactPossiblyAffected {
		t.Fatalf("Status = %q, want possibly affected for malformed compatible release", decision.Status)
	}
	if decision.Reason != version.SupplyChainVersionReasonMalformedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, version.SupplyChainVersionReasonMalformedRange)
	}
	testutil.AssertContainsString(t, decision.MissingEvidence, version.SupplyChainMissingMalformedRange)
}

func TestEvaluatePyPIMatchFailsClosedForLocalVersionSpecifier(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"pypi",
		"1.2.1+consumer.1",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: ">=1.2+advisory.1"}},
	)

	if decision.Status != finding.SupplyChainImpactPossiblyAffected {
		t.Fatalf("Status = %q, want possibly affected for malformed local-version specifier", decision.Status)
	}
	if decision.Reason != version.SupplyChainVersionReasonMalformedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, version.SupplyChainVersionReasonMalformedRange)
	}
	testutil.AssertContainsString(t, decision.MissingEvidence, version.SupplyChainMissingMalformedRange)
}

func TestBuildSupplyChainImpactFindingsMatchesGoModulePseudoVersions(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-gomod", "CVE-2026-59012", 7.9),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-gomod",
			"CVE-2026-59012",
			"pkg:golang/golang.org/x/crypto",
			"gomod",
			"golang.org/x/crypto",
			">=v0.0.0 <v0.0.0-20240203123456-bbbbbbbbbbbb",
			"v0.0.0-20240203123456-bbbbbbbbbbbb",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-gomod",
			"pkg:golang/golang.org/x/crypto",
			testutil.RepositoryID,
			"v0.0.0-20240202123456-abcdef123456",
			[]string{"golang.org/x/crypto"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59012"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != "go_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want go_semver_affected_range", got.MatchReason)
	}
}

func TestBuildSupplyChainImpactFindingsMatchesComposerConstraints(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-composer", "CVE-2026-59013", 8.4),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-composer",
			"CVE-2026-59013",
			"pkg:composer/symfony/http-foundation",
			"composer",
			"symfony/http-foundation",
			"^6.0 || ~5.4.0",
			"6.4.12",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-composer",
			"pkg:composer/symfony/http-foundation",
			testutil.RepositoryID,
			"5.4.7",
			[]string{"symfony/http-foundation"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59013"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != finding.SupplyChainVersionReasonComposerSemverAffectedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, finding.SupplyChainVersionReasonComposerSemverAffectedRange)
	}
}

func TestEvaluateComposerMatchFailsClosedForBranchAlias(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"composer",
		"dev-main",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: "dev-main as 1.0.x-dev"}},
	)

	if decision.Status != finding.SupplyChainImpactPossiblyAffected {
		t.Fatalf("Status = %q, want possibly affected for branch alias", decision.Status)
	}
	if decision.Reason != version.SupplyChainVersionReasonMalformedInstalled {
		t.Fatalf("Reason = %q, want %q", decision.Reason, version.SupplyChainVersionReasonMalformedInstalled)
	}
	testutil.AssertContainsString(t, decision.MissingEvidence, version.SupplyChainMissingMalformedInstalled)
}

func TestBuildSupplyChainImpactFindingsMatchesRubyGemsPessimisticConstraint(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-ruby", "CVE-2026-59014", 7.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-ruby",
			"CVE-2026-59014",
			"pkg:gem/rails",
			"rubygems",
			"rails",
			"~> 7.1.0",
			"7.1.4",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-ruby",
			"pkg:gem/rails",
			testutil.RepositoryID,
			"7.1.3",
			[]string{"rails"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-59014"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != finding.SupplyChainVersionReasonRubyGemsAffectedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, finding.SupplyChainVersionReasonRubyGemsAffectedRange)
	}
}

func TestEvaluateRubyGemsMatchHandlesPrereleaseRequirement(t *testing.T) {
	t.Parallel()

	decision := version.EvaluateSupplyChainVersionMatch(
		"rubygems",
		"2.2.beta.12",
		"",
		"",
		[]supplychainmodel.AffectedPackage{{AffectedRangeRaw: "~> 2.2.beta"}},
	)

	if decision.Status != finding.SupplyChainImpactAffectedExact {
		t.Fatalf("Status = %q, want affected exact for prerelease requirement", decision.Status)
	}
	if decision.Reason != finding.SupplyChainVersionReasonRubyGemsAffectedRange {
		t.Fatalf("Reason = %q, want %q", decision.Reason, finding.SupplyChainVersionReasonRubyGemsAffectedRange)
	}
}
