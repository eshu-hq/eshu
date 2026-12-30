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
)

func TestBuildSupplyChainImpactFindingsMatchesPubLockfileSemverAndKeepsRangeOnlyPartial(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-pub-http", "CVE-2026-1092", 8.2),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-pub-http",
			"CVE-2026-1092",
			"pub://pub.dev/http",
			"Pub",
			"http",
			"1.3.0",
		),
		pubLockfileConsumptionFact(
			"consume-pub-http",
			"pub://pub.dev/http",
			testutil.RepositoryID,
			"1.2.2",
		),
		testutil.VulnerabilityCVEFact("cve-pub-collection", "CVE-2026-1093", 6.9),
		testutil.VulnerabilityAffectedPackageRangeFact(
			"affected-pub-collection",
			"CVE-2026-1093",
			"pub://pub.dev/collection",
			"pub",
			"collection",
			"1.19.0",
		),
		testutil.PackageConsumptionFactWithRange(
			"consume-pub-collection",
			"pub://pub.dev/collection",
			testutil.RepositoryID,
			"^1.18.0",
		),
	})

	byCVE := findingtest.SupplyChainImpactFindingsByCVE(findings)
	exact := byCVE["CVE-2026-1092"]
	findingtest.AssertSupplyChainImpactStatus(t, exact, scfinding.SupplyChainImpactAffectedExact)
	if exact.ObservedVersion != "1.2.2" {
		t.Fatalf("ObservedVersion = %q, want Pub lockfile version 1.2.2", exact.ObservedVersion)
	}
	if exact.RequestedRange != "1.2.2" {
		t.Fatalf("RequestedRange = %q, want preserved Pub lockfile request 1.2.2", exact.RequestedRange)
	}
	if exact.VulnerableRange == "" {
		t.Fatalf("VulnerableRange = blank, want advisory SEMVER range preserved")
	}
	if exact.FixedVersion != "1.3.0" {
		t.Fatalf("FixedVersion = %q, want 1.3.0", exact.FixedVersion)
	}
	if exact.MatchReason != "pub_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want pub_semver_affected_range", exact.MatchReason)
	}
	if exact.DetectionProfile != scfinding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want precise for exact Pub lockfile match", exact.DetectionProfile)
	}

	rangeOnly := byCVE["CVE-2026-1093"]
	findingtest.AssertSupplyChainImpactStatus(t, rangeOnly, scfinding.SupplyChainImpactPossiblyAffected)
	if rangeOnly.ObservedVersion != "" {
		t.Fatalf("ObservedVersion = %q, want blank for Pub manifest range-only evidence", rangeOnly.ObservedVersion)
	}
	if rangeOnly.RequestedRange != "^1.18.0" {
		t.Fatalf("RequestedRange = %q, want Pub manifest range ^1.18.0", rangeOnly.RequestedRange)
	}
	if rangeOnly.MatchReason != "range_only_manifest" {
		t.Fatalf("MatchReason = %q, want range_only_manifest", rangeOnly.MatchReason)
	}
	testutil.AssertContainsString(t, rangeOnly.MissingEvidence, "installed package version missing")
}

func pubLockfileConsumptionFact(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
) facts.Envelope {
	envelope := testutil.PackageConsumptionFactWithRange(factID, packageID, repositoryID, dependencyRange)
	envelope.Payload["lockfile"] = true
	return envelope
}
