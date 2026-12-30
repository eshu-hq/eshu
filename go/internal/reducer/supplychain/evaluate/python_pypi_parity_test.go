// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

func TestBuildSupplyChainImpactFindingsProvesPyPILockfileExactVersions(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-pypi-affected", "CVE-2026-99901", 8.4),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-pypi-requests",
			"CVE-2026-99901",
			"pkg:pypi/requests",
			"pypi",
			"requests",
			"2.32.0",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-pypi-requests",
			"pkg:pypi/requests",
			testutil.RepositoryID,
			"2.31.0",
			[]string{"requests"},
			1,
			true,
		),

		testutil.VulnerabilityCVEFact("cve-pypi-fixed", "CVE-2026-99902", 8.4),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-pypi-jinja",
			"CVE-2026-99902",
			"pkg:pypi/jinja2",
			"PyPI",
			"Jinja2",
			"3.1.5",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-pypi-jinja",
			"pkg:pypi/jinja2",
			testutil.RepositoryID,
			"3.1.5",
			[]string{"Jinja2"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)
	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-99901"], scfinding.SupplyChainImpactAffectedExact)
	if got["CVE-2026-99901"].ObservedVersion != "2.31.0" {
		t.Fatalf("affected ObservedVersion = %q, want exact PyPI lockfile version", got["CVE-2026-99901"].ObservedVersion)
	}
	if got["CVE-2026-99901"].MatchReason != "pypi_pep440_affected_range" {
		t.Fatalf("affected MatchReason = %q, want pypi_pep440_affected_range", got["CVE-2026-99901"].MatchReason)
	}
	if got["CVE-2026-99901"].DetectionProfile != scfinding.DetectionProfilePrecise {
		t.Fatalf("affected DetectionProfile = %q, want precise", got["CVE-2026-99901"].DetectionProfile)
	}

	findingtest.AssertSupplyChainImpactStatus(t, got["CVE-2026-99902"], scfinding.SupplyChainImpactNotAffectedKnownFixed)
	if got["CVE-2026-99902"].MatchReason != "pypi_pep440_known_fixed" {
		t.Fatalf("fixed MatchReason = %q, want pypi_pep440_known_fixed", got["CVE-2026-99902"].MatchReason)
	}
	if got["CVE-2026-99902"].DetectionProfile != scfinding.DetectionProfilePrecise {
		t.Fatalf("fixed DetectionProfile = %q, want precise", got["CVE-2026-99902"].DetectionProfile)
	}
}

func TestBuildSupplyChainImpactFindingsKeepsPyPIManifestRangesPossible(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-pypi-range", "CVE-2026-99903", 6.2),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-pypi-range",
			"CVE-2026-99903",
			"pkg:pypi/urllib3",
			"pypi",
			"urllib3",
			"2.5.0",
		),
		testutil.PackageConsumptionFactWithChain(
			"consume-pypi-range",
			"pkg:pypi/urllib3",
			testutil.RepositoryID,
			">=2.0,<3",
			[]string{"urllib3"},
			1,
			true,
		),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-99903"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactPossiblyAffected)
	if got.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want blank for manifest-only range", got.ObservedVersion)
	}
	if got.MatchReason != version.SupplyChainVersionReasonRangeOnlyManifest {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, version.SupplyChainVersionReasonRangeOnlyManifest)
	}
	if got.DetectionProfile != scfinding.DetectionProfileComprehensive {
		t.Fatalf("DetectionProfile = %q, want comprehensive for range-only manifest", got.DetectionProfile)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, version.SupplyChainMissingInstalledVersion)
}
