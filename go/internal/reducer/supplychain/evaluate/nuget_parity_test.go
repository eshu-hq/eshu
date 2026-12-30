// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func TestBuildSupplyChainImpactFindingsMatchesNuGetBracketRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-bracket", "CVE-2026-10150", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-bracket",
			"CVE-2026-10150",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4)",
			"13.0.4",
		),
		testutil.NuGetLockfileConsumptionFactWithChain(
			"consume-nuget-bracket",
			"pkg:nuget/newtonsoft.json",
			testutil.RepositoryID,
			"13.0.3",
			[]string{"Newtonsoft.Json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10150"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.MatchReason != finding.SupplyChainVersionReasonNuGetSemverAffectedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, finding.SupplyChainVersionReasonNuGetSemverAffectedRange)
	}
	if got.VulnerableRange != "[13.0.0,13.0.4)" {
		t.Fatalf("VulnerableRange = %q, want bracket range preserved", got.VulnerableRange)
	}
	findingtest.AssertSupplyChainReachability(
		t,
		got,
		finding.SupplyChainReachabilityReachable,
		"nuget",
		"nuget_dependency_path",
	)
}

func TestBuildSupplyChainImpactFindingsMarksNuGetFixedVersionSafe(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-fixed", "CVE-2026-10151", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-fixed",
			"CVE-2026-10151",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4)",
			"13.0.4",
		),
		testutil.NuGetLockfileConsumptionFactWithChain(
			"consume-nuget-fixed",
			"pkg:nuget/newtonsoft.json",
			testutil.RepositoryID,
			"13.0.4",
			[]string{"Newtonsoft.Json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10151"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactNotAffectedKnownFixed)
	if got.MatchReason != finding.SupplyChainVersionReasonNuGetSemverKnownFixed {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, finding.SupplyChainVersionReasonNuGetSemverKnownFixed)
	}
	if got.ObservedVersion != "13.0.4" || got.FixedVersion != "13.0.4" {
		t.Fatalf("version truth = observed %q fixed %q, want 13.0.4/13.0.4", got.ObservedVersion, got.FixedVersion)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsNuGetLockfileRequestedRangeSeparate(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 12, 10, 0, 0, time.UTC)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-requested", "CVE-2026-10152", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-requested",
			"CVE-2026-10152",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4)",
			"13.0.4",
		),
		testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"dotnet-worker",
			"packages.lock.json",
			"Newtonsoft.Json",
			"nuget",
			"13.0.3",
			observedAt,
			map[string]any{
				"section":           "packages.lock.json:net8.0",
				"lockfile":          true,
				"requested_range":   "[13.0.0, 14.0.0)",
				"dependency_path":   []any{"Newtonsoft.Json"},
				"dependency_depth":  1,
				"direct_dependency": true,
			},
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10152"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "13.0.3" {
		t.Fatalf("ObservedVersion = %q, want exact lockfile version", got.ObservedVersion)
	}
	if got.RequestedRange != "[13.0.0, 14.0.0)" {
		t.Fatalf("RequestedRange = %q, want lockfile requested range", got.RequestedRange)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsNuGetManifestOnlyPartial(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 12, 12, 0, 0, time.UTC)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-manifest-only", "CVE-2026-10155", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-manifest-only",
			"CVE-2026-10155",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4)",
			"13.0.4",
		),
		testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"dotnet-worker",
			"Worker.csproj",
			"Newtonsoft.Json",
			"nuget",
			"13.0.3",
			observedAt,
			map[string]any{
				"section":           "PackageReference",
				"requested_version": "13.0.3",
			},
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10155"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want empty without packages.lock.json evidence", got.ObservedVersion)
	}
	if got.RequestedRange != "13.0.3" {
		t.Fatalf("RequestedRange = %q, want manifest requested version", got.RequestedRange)
	}
	if len(got.DependencyPath) != 0 || got.DependencyDepth != 0 || got.DirectDependency != nil {
		t.Fatalf(
			"dependency chain = path %#v depth %d direct %#v, want empty until packages.lock.json proves it",
			got.DependencyPath,
			got.DependencyDepth,
			got.DirectDependency,
		)
	}
	if got.MatchReason != version.SupplyChainVersionReasonRangeOnlyManifest {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, version.SupplyChainVersionReasonRangeOnlyManifest)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, version.SupplyChainMissingInstalledVersion)
}

func TestBuildSupplyChainImpactFindingsKeepsNuGetUnresolvedPropertyPartial(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 12, 15, 0, 0, time.UTC)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-unresolved", "CVE-2026-10153", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-unresolved",
			"CVE-2026-10153",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4)",
			"13.0.4",
		),
		testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"dotnet-worker",
			"Worker.csproj",
			"Newtonsoft.Json",
			"nuget",
			"$(NewtonsoftJsonVersion)",
			observedAt,
			map[string]any{
				"section":                     "PackageReference",
				"requested_version":           "$(NewtonsoftJsonVersion)",
				"version_evidence":            "unresolved_msbuild_property",
				"unresolved_msbuild_property": "NewtonsoftJsonVersion",
				"partial_evidence":            true,
			},
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10153"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want empty for unresolved MSBuild property", got.ObservedVersion)
	}
	if got.MatchReason != version.SupplyChainVersionReasonRangeOnlyManifest {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, version.SupplyChainVersionReasonRangeOnlyManifest)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "msbuild property unresolved: NewtonsoftJsonVersion")
	testutil.AssertContainsString(t, got.MissingEvidence, version.SupplyChainMissingInstalledVersion)
}

func TestBuildSupplyChainImpactFindingsFailsClosedForMalformedNuGetRange(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-nuget-malformed", "CVE-2026-10154", 8.1),
		testutil.VulnerabilityAffectedPackageRawRangeFact(
			"affected-nuget-malformed",
			"CVE-2026-10154",
			"pkg:nuget/newtonsoft.json",
			"nuget",
			"Newtonsoft.Json",
			"[13.0.0,13.0.4",
			"13.0.4",
		),
		testutil.NuGetLockfileConsumptionFactWithChain(
			"consume-nuget-malformed",
			"pkg:nuget/newtonsoft.json",
			testutil.RepositoryID,
			"13.0.3",
			[]string{"Newtonsoft.Json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-10154"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.MatchReason != version.SupplyChainVersionReasonMalformedRange {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, version.SupplyChainVersionReasonMalformedRange)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, version.SupplyChainMissingMalformedRange)
}
