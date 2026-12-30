// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsMatchesGoModuleRangeAndReachability(t *testing.T) {
	t.Parallel()

	packageID := "gomod://proxy.golang.org/golang.org/x/text"
	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("go-cve-1", "GO-2022-1059", 7.5),
		testutil.VulnerabilityAffectedPackageGoRangeFact(
			"go-affected-1",
			"GO-2022-1059",
			packageID,
			"golang.org/x/text",
			"0.3.8",
		),
		testutil.PackageConsumptionFactWithRange("go-consume-1", packageID, testutil.RepositoryID, "v0.3.7"),
		testutil.GoModuleEvidenceEnvelope(t, testutil.RepositoryID, "go.mod", "golang.org/x/text", "v0.3.7", false, "", ""),
		testutil.GoReachabilityEnvelope(t, testutil.RepositoryID, "GO-2022-1059", "golang.org/x/text", "v0.3.7", "golang.org/x/text/language", "Parse", "symbol"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["GO-2022-1059"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.ObservedVersion != "v0.3.7" || got.RequestedRange != "v0.3.7" {
		t.Fatalf("version readback = observed %q requested %q, want go.mod version on both fields", got.ObservedVersion, got.RequestedRange)
	}
	if got.MatchReason != "go_semver_affected_range" {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, "go_semver_affected_range")
	}
	if got.DetectionProfile != scfinding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want %q", got.DetectionProfile, scfinding.DetectionProfilePrecise)
	}
	if got.RuntimeReachability != string(screach.GoVulnReachabilitySymbolReachable) {
		t.Fatalf("RuntimeReachability = %q, want symbol reachability", got.RuntimeReachability)
	}
	if testutil.ContainsString(got.MissingEvidence, "govulncheck call-graph evidence missing") {
		t.Fatalf("MissingEvidence = %#v, should not hide present call-path proof", got.MissingEvidence)
	}
}

func TestBuildSupplyChainImpactFindingsJoinsGoReachabilityThroughCVEAlias(t *testing.T) {
	t.Parallel()

	const advisoryID = "GO-2026-9229"
	const cveID = "CVE-2026-9229"
	const modulePath = "golang.org/x/text"
	packageID := "gomod://proxy.golang.org/" + modulePath
	advisory := testutil.VulnerabilityCVEFact("go-cve-alias", cveID, 7.5)
	advisory.Payload["advisory_id"] = advisoryID
	advisory.Payload["aliases"] = []any{advisoryID, cveID}
	affected := testutil.VulnerabilityAffectedPackageGoRangeFact("go-affected-alias", cveID, packageID, modulePath, "0.3.8")
	affected.Payload["advisory_id"] = advisoryID
	reach := testutil.GoReachabilityEnvelope(t, testutil.RepositoryID, advisoryID, modulePath, "v0.3.7", modulePath+"/language", "Parse", "symbol")
	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		advisory,
		affected,
		testutil.PackageConsumptionFactWithRange("go-consume-alias", packageID, testutil.RepositoryID, "v0.3.7"),
		testutil.GoModuleEvidenceEnvelope(t, testutil.RepositoryID, "go.mod", modulePath, "v0.3.7", false, "", ""),
		reach,
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)[cveID]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedExact)
	if got.RuntimeReachability != string(screach.GoVulnReachabilitySymbolReachable) {
		t.Fatalf("RuntimeReachability = %q, want symbol reachability for %s via %s", got.RuntimeReachability, cveID, advisoryID)
	}
	if testutil.ContainsString(got.MissingEvidence, "govulncheck call-graph evidence missing") {
		t.Fatalf("MissingEvidence = %#v, should include the GO advisory call-path proof", got.MissingEvidence)
	}
	if !testutil.ContainsString(got.EvidenceFactIDs, reach.FactID) {
		t.Fatalf("EvidenceFactIDs = %#v, want GO advisory reachability fact %s", got.EvidenceFactIDs, reach.FactID)
	}
}

func TestGoReachabilityCVEAliasAmbiguityDoesNotClaimCallProof(t *testing.T) {
	t.Parallel()

	const cveID = "CVE-2026-9229"
	const modulePath = "golang.org/x/text"
	first := testutil.GoAffectedPackageEnvelope(t, "GO-2026-9229-A", modulePath)
	first.Payload["cve_id"] = cveID
	second := testutil.GoAffectedPackageEnvelope(t, "GO-2026-9229-B", modulePath)
	second.Payload["cve_id"] = cveID
	index, _, err := evaluate.BuildSupplyChainImpactIndexWithQuarantine([]facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, testutil.RepositoryID, "go.mod", modulePath, "v0.3.7", false, "", ""),
		first,
		second,
		testutil.GoReachabilityEnvelope(t, testutil.RepositoryID, "GO-2026-9229-A", modulePath, "v0.3.7", modulePath+"/language", "Parse", "symbol"),
	})
	if err != nil {
		t.Fatalf("build index: %v", err)
	}
	if _, ok := index.GoReachability[screach.GoSupplyChainReachabilityKey(cveID, modulePath, testutil.RepositoryID)]; ok {
		t.Fatal("ambiguous CVE alias must not claim one GO advisory's call-path proof")
	}
}

func TestBuildSupplyChainImpactFindingsUsesGoModResolvedReplacementVersion(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 12, 0, 0, 0, time.UTC)
	packageID := "gomod://proxy.golang.org/golang.org/x/text"
	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("go-cve-fixed", "GO-2022-1059", 7.5),
		testutil.VulnerabilityAffectedPackageGoRangeFact(
			"go-affected-fixed",
			"GO-2022-1059",
			packageID,
			"golang.org/x/text",
			"0.3.8",
		),
		testutil.PackageManifestDependencyFactWithMetadata(
			testutil.RepositoryID,
			"go-service",
			"go.mod",
			"golang.org/x/text",
			"go",
			"v0.3.7",
			observedAt,
			map[string]any{
				"section":              "require",
				"direct_dependency":    true,
				"dependency_path":      []any{"golang.org/x/text"},
				"dependency_depth":     1,
				"replacement_path":     "golang.org/x/text",
				"replacement_version":  "v0.21.0",
				"resolved_module_path": "golang.org/x/text",
				"resolved_version":     "v0.21.0",
			},
		),
		testutil.GoModuleEvidenceEnvelope(t, testutil.RepositoryID, "go.mod", "golang.org/x/text", "v0.3.7", false, "golang.org/x/text", "v0.21.0"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["GO-2022-1059"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactNotAffectedKnownFixed)
	if got.RequestedRange != "v0.3.7" {
		t.Fatalf("RequestedRange = %q, want declared go.mod require version", got.RequestedRange)
	}
	if got.ObservedVersion != "v0.21.0" {
		t.Fatalf("ObservedVersion = %q, want resolved replacement version", got.ObservedVersion)
	}
	if got.MatchReason != "go_semver_known_fixed" {
		t.Fatalf("MatchReason = %q, want %q", got.MatchReason, "go_semver_known_fixed")
	}
	if got.DetectionProfile != scfinding.DetectionProfilePrecise {
		t.Fatalf("DetectionProfile = %q, want %q", got.DetectionProfile, scfinding.DetectionProfilePrecise)
	}
	if !testutil.ContainsString(got.MissingEvidence, "govulncheck call-graph evidence missing") {
		t.Fatalf("MissingEvidence = %#v, want explicit missing govulncheck evidence", got.MissingEvidence)
	}
}

func TestBuildSupplyChainImpactFindingsRejectsGoSumChecksumOnlyEvidence(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 5, 31, 12, 15, 0, 0, time.UTC)
	packageID := "gomod://proxy.golang.org/golang.org/x/text"
	checksum := facts.Envelope{
		FactID:      "checksum-only-go-sum",
		FactKind:    factload.FactKindContentEntity,
		ObservedAt:  observedAt,
		SourceRef:   facts.Ref{SourceSystem: "git"},
		IsTombstone: false,
		Payload: map[string]any{
			"repo_id":       testutil.RepositoryID,
			"repo_name":     "go-service",
			"relative_path": "go.sum",
			"entity_type":   "Variable",
			"entity_name":   "golang.org/x/text",
			"entity_metadata": map[string]any{
				"config_kind":     "dependency_checksum",
				"package_manager": "go",
				"value":           "v0.3.7",
				"section":         "go-sum",
				"lockfile":        true,
				"ambiguous":       true,
				"checksum_kind":   "module",
			},
		},
	}

	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("go-cve-checksum", "GO-2022-1059", 7.5),
		testutil.VulnerabilityAffectedPackageGoRangeFact(
			"go-affected-checksum",
			"GO-2022-1059",
			packageID,
			"golang.org/x/text",
			"0.3.8",
		),
		checksum,
	})

	if len(findings) != 0 {
		t.Fatalf("len(findings) = %d, want zero; go.sum checksum-only evidence must not prove installed Go module impact: %#v", len(findings), findings)
	}
}

func TestBuildSupplyChainImpactFindingsFailsClosedForMalformedGoAdvisoryRange(t *testing.T) {
	t.Parallel()

	packageID := "gomod://proxy.golang.org/golang.org/x/text"
	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("go-cve-malformed", "GO-2026-998", 6.1),
		testutil.VulnerabilityAffectedPackageMalformedRangeFact(
			"go-affected-malformed",
			"GO-2026-998",
			packageID,
			"gomod",
			"golang.org/x/text",
			"not-a-version",
			"0.3.8",
		),
		testutil.PackageConsumptionFactWithRange("go-consume-malformed", packageID, testutil.RepositoryID, "v0.3.7"),
	})

	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["GO-2026-998"]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactPossiblyAffected)
	if got.MatchReason != "malformed_advisory_range" {
		t.Fatalf("MatchReason = %q, want malformed_advisory_range", got.MatchReason)
	}
	testutil.AssertContainsString(t, got.MissingEvidence, "advisory version range malformed")
	testutil.AssertContainsString(t, got.MissingEvidence, "govulncheck call-graph evidence missing")
}
