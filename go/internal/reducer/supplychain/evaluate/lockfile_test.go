// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func TestBuildSupplyChainImpactFindingsUsesOwnedLockfileVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-vite", "CVE-2026-39365", 5.3),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-vite",
			"CVE-2026-39365",
			"pkg:npm/vite",
			"npm",
			"vite",
			"6.4.2",
		),
		testutil.PackageVersionFact("registry-version-vite", "pkg:npm/vite", "pkg:npm/vite@8.0.0", "8.0.0"),
		testutil.PackageConsumptionFactWithRange("consume-vite", "pkg:npm/vite", testutil.RepositoryID, "5.4.21"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-39365"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "5.4.21" {
		t.Fatalf("ObservedVersion = %q, want owned package-lock version 5.4.21", got.ObservedVersion)
	}
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	if got.RuntimeReachability != finding.JsTSPackageAPIMissingEvidence {
		t.Fatalf("RuntimeReachability = %q, want JS/TS package API missing evidence", got.RuntimeReachability)
	}
	if !testutil.StringSliceContains(got.MissingEvidence, reach.JsTSParserOrSCIPMissingReason) {
		t.Fatalf("MissingEvidence = %#v, want JS/TS parser or SCIP package API gap", got.MissingEvidence)
	}
	testutil.AssertNotContainsString(t, got.MissingEvidence, "image or SBOM attachment evidence missing")
	path := strings.Join(got.EvidencePath, " -> ")
	if strings.Contains(path, chain.PackageRegistryPackageVersionFactKind) {
		t.Fatalf("EvidencePath = %#v, must not treat registry versions as installed versions", got.EvidencePath)
	}
	if !strings.Contains(path, correlation.PackageConsumptionFactKind) {
		t.Fatalf("EvidencePath = %#v, want package consumption evidence", got.EvidencePath)
	}
}

func TestBuildSupplyChainImpactFindingsExposesDependencyChain(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-fsevents", "CVE-2026-47138", 9.1),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-fsevents",
			"CVE-2026-47138",
			"pkg:npm/fsevents",
			"npm",
			"fsevents",
			"2.3.4",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-fsevents",
			"pkg:npm/fsevents",
			testutil.RepositoryID,
			"2.3.3",
			[]string{"vite", "rollup", "fsevents"},
			3,
			false,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-47138"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if !reflect.DeepEqual(got.DependencyPath, []string{"vite", "rollup", "fsevents"}) {
		t.Fatalf("DependencyPath = %#v, want vite -> rollup -> fsevents", got.DependencyPath)
	}
	if got.DependencyDepth != 3 {
		t.Fatalf("DependencyDepth = %d, want 3", got.DependencyDepth)
	}
	if got.DirectDependency == nil || *got.DirectDependency {
		t.Fatalf("DirectDependency = %#v, want false for transitive lockfile dependency", got.DirectDependency)
	}
}

func TestBuildSupplyChainImpactFindingsUsesCargoLockfileVersion(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-serde-json", "CVE-2026-64900", 8.4),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-serde-json",
			"CVE-2026-64900",
			"pkg:cargo/serde_json",
			"cargo",
			"serde_json",
			"1.0.120",
		),
		cargoLockfileConsumptionFactWithChain(
			"consume-serde-json",
			"pkg:cargo/serde_json",
			testutil.RepositoryID,
			"1.0.116",
			[]string{"serde_json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-64900"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "1.0.116" {
		t.Fatalf("ObservedVersion = %q, want Cargo.lock version 1.0.116", got.ObservedVersion)
	}
	if got.RuntimeReachability != "package_manifest" {
		t.Fatalf("RuntimeReachability = %q, want package_manifest", got.RuntimeReachability)
	}
	if got.MatchReason != "cargo_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want cargo_semver_affected_range", got.MatchReason)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact Cargo lockfile match", got.DetectionProfile)
	}
	if !reflect.DeepEqual(got.DependencyPath, []string{"serde_json"}) {
		t.Fatalf("DependencyPath = %#v, want direct Cargo lockfile path", got.DependencyPath)
	}
	findingtest.AssertSupplyChainReachability(
		t,
		got,
		finding.SupplyChainReachabilityReachable,
		"cargo",
		"cargo_dependency_path",
	)
}

func TestBuildSupplyChainImpactFindingsMarksCargoLockfileVersionKnownFixed(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-fixed-serde-json", "CVE-2026-64901", 6.7),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-fixed-serde-json",
			"CVE-2026-64901",
			"pkg:cargo/serde_json",
			"cargo",
			"serde_json",
			"1.0.120",
		),
		cargoLockfileConsumptionFactWithChain(
			"consume-fixed-serde-json",
			"pkg:cargo/serde_json",
			testutil.RepositoryID,
			"1.0.120",
			[]string{"serde_json"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-64901"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactNotAffectedKnownFixed)
	if got.MatchReason != "cargo_semver_known_fixed" {
		t.Fatalf("MatchReason = %q, want cargo_semver_known_fixed", got.MatchReason)
	}
	if got.DetectionProfile != finding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact Cargo known-fixed match", got.DetectionProfile)
	}
	if got.RuntimeReachability != "known_fixed" {
		t.Fatalf("RuntimeReachability = %q, want known_fixed", got.RuntimeReachability)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsCargoManifestVersionRangeOnly(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 18, 0, 0, 0, time.UTC)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-cargo-manifest", "CVE-2026-64902", 7.9),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-cargo-manifest",
			"CVE-2026-64902",
			"pkg:cargo/serde_json",
			"cargo",
			"serde_json",
			"1.0.120",
		),
		testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"rust-api",
			"Cargo.toml",
			"serde_json",
			"cargo",
			"1.0.116",
			observedAt,
			map[string]any{
				"section":          "dependencies",
				"dependency_scope": "runtime",
			},
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-64902"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want blank because Cargo.toml values are ranges, not installed versions", got.ObservedVersion)
	}
	if got.RequestedRange != "1.0.116" {
		t.Fatalf("RequestedRange = %q, want Cargo manifest range 1.0.116", got.RequestedRange)
	}
	if got.MatchReason != "range_only_manifest" {
		t.Fatalf("MatchReason = %q, want range_only_manifest", got.MatchReason)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "installed package version missing")
}

func TestBuildSupplyChainImpactFindingsLeavesRangeDependencyPossiblyAffected(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-vite", "CVE-2026-39365", 5.3),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-vite",
			"CVE-2026-39365",
			"pkg:npm/vite",
			"npm",
			"vite",
			"6.4.2",
		),
		testutil.PackageConsumptionFactWithRange("consume-vite", "pkg:npm/vite", testutil.RepositoryID, "^5.4.11"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-39365"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want blank for non-exact manifest range", got.ObservedVersion)
	}
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
}

func TestBuildSupplyChainImpactFindingsMarksOwnedFixedVersionKnownFixed(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-vite", "CVE-2026-39365", 5.3),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-vite",
			"CVE-2026-39365",
			"pkg:npm/vite",
			"npm",
			"vite",
			"6.4.2",
		),
		testutil.PackageConsumptionFactWithRange("consume-vite", "pkg:npm/vite", testutil.RepositoryID, "6.4.2"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-39365"]
	findingtest.AssertSupplyChainImpactStatus(t, got, finding.SupplyChainImpactNotAffectedKnownFixed)
	if got.ObservedVersion != "6.4.2" {
		t.Fatalf("ObservedVersion = %q, want owned package-lock fixed version 6.4.2", got.ObservedVersion)
	}
}

func TestExactManifestDependencyVersionRejectsNonVersionSpecifiers(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"^8.20.0",
		"~8.20.0",
		">=8.20.0",
		"8.x",
		"latest",
		"workspace:^8.20.0",
		"$(PackageVersion)",
		"[13.0.3]",
		"file:../ws",
		"npm:ws@8.20.0",
		"github:websockets/ws",
		"https://registry.npmjs.org/ws/-/ws-8.20.0.tgz",
	} {
		if got, ok := version.ExactManifestDependencyVersion(raw); ok {
			t.Fatalf("exactManifestDependencyVersion(%q) = %q, true; want rejected", raw, got)
		}
	}

	if got, ok := version.ExactManifestDependencyVersion("8.20.0"); !ok || got != "8.20.0" {
		t.Fatalf("exactManifestDependencyVersion(8.20.0) = %q, %v; want 8.20.0, true", got, ok)
	}
}

func cargoLockfileConsumptionFactWithChain(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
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
	envelope.Payload["lockfile"] = true
	return envelope
}
