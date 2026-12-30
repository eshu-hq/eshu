// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package findingtest

import (
	"strings"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

func sampleFinding() scfinding.SupplyChainImpactFinding {
	return scfinding.SupplyChainImpactFinding{
		CVEID:           "CVE-2026-0001",
		AdvisoryID:      "OSV-1",
		PackageID:       "pkg:npm/example",
		Status:          scfinding.SupplyChainImpactAffectedExact,
		MatchReason:     "exact_version_match",
		FixedVersion:    "1.3.0",
		SubjectDigest:   "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		EvidenceFactIDs: []string{"fact-1"},
		AlternateSeverities: []scfinding.AlternateSeverity{
			{Source: "nvd", Score: 7.5},
		},
		FixedVersionBranches: []scfinding.FixedVersionBranch{
			{Version: "1.3.0", Source: "osv"},
			{Version: " 2.0.1 ", Source: "nvd"},
		},
		AdvisorySources: []scfinding.AdvisorySourceObservation{
			{Source: "osv", AdvisoryID: "OSV-1", SourceUpdatedAt: "2026-01-02T00:00:00Z"},
		},
		RuntimeReachability: "reachable",
		Reachability: &scfinding.SupplyChainReachability{
			State:    scfinding.SupplyChainReachabilityReachable,
			Source:   "govulncheck",
			Evidence: "symbol",
		},
	}
}

func TestStatusAndReachabilityAssertionsAcceptMatchingFinding(t *testing.T) {
	t.Parallel()

	finding := sampleFinding()
	AssertSupplyChainImpactStatus(t, finding, scfinding.SupplyChainImpactAffectedExact)
	AssertVendorLineVerdict(t, finding, scfinding.SupplyChainImpactAffectedExact, "exact_version_match")
	AssertSupplyChainReachability(t, finding,
		scfinding.SupplyChainReachabilityReachable, "govulncheck", "symbol")
	WantReachability(t, finding, scfinding.SupplyChainReachabilityReachable, "reachable")
}

func TestFindingSelections(t *testing.T) {
	t.Parallel()

	first := sampleFinding()
	second := sampleFinding()
	second.CVEID = "CVE-2026-0002"
	second.SubjectDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	findings := []scfinding.SupplyChainImpactFinding{first, second}

	byCVE := SupplyChainImpactFindingsByCVE(findings)
	if len(byCVE) != 2 || byCVE["CVE-2026-0002"].SubjectDigest != second.SubjectDigest {
		t.Fatalf("SupplyChainImpactFindingsByCVE = %v", byCVE)
	}
	got := SupplyChainImpactFindingForDigest(t, findings, second.SubjectDigest)
	if got.CVEID != "CVE-2026-0002" {
		t.Fatalf("FindingForDigest picked %q, want CVE-2026-0002", got.CVEID)
	}
	one := OneRecordFinding(t, findings[:1])
	if one.CVEID != "CVE-2026-0001" {
		t.Fatalf("OneRecordFinding = %q, want CVE-2026-0001", one.CVEID)
	}
	if summary := RepDirectSummary(findings); !strings.Contains(summary, "OSV-1") {
		t.Fatalf("RepDirectSummary = %q, want it to name the advisory", summary)
	}
}

func TestFindingPredicates(t *testing.T) {
	t.Parallel()

	finding := sampleFinding()
	if !FindingHasAdvisorySource(finding, "osv", "OSV-1", "2026-01-02T00:00:00Z") {
		t.Fatal("FindingHasAdvisorySource missed the recorded source")
	}
	if !FindingHasAdvisorySource(finding, "osv", "", "") {
		t.Fatal("FindingHasAdvisorySource missed wildcard advisoryID/modifiedAt")
	}
	if FindingHasAdvisorySource(finding, "osv", "OSV-OTHER", "2026-01-02T00:00:00Z") {
		t.Fatal("FindingHasAdvisorySource matched wrong advisoryID")
	}
	if FindingHasAdvisorySource(finding, "osv", "OSV-1", "2099-01-01T00:00:00Z") {
		t.Fatal("FindingHasAdvisorySource matched wrong modifiedAt")
	}
	if FindingHasAdvisorySource(finding, "nvd", "OSV-1", "2026-01-02T00:00:00Z") {
		t.Fatal("FindingHasAdvisorySource matched the wrong source")
	}
	if !FindingHasAlternateSeverity(finding, "nvd", 7.5) {
		t.Fatal("FindingHasAlternateSeverity missed the recorded severity")
	}
	if FindingHasAlternateSeverity(finding, "nvd", 9.9) {
		t.Fatal("FindingHasAlternateSeverity matched the wrong score")
	}
	if !FindingHasFixedVersionBranch(finding, "1.3.0", "osv") {
		t.Fatal("FindingHasFixedVersionBranch missed the recorded branch")
	}
	if FindingHasFixedVersionBranch(finding, "1.3.0", "nvd") {
		t.Fatal("FindingHasFixedVersionBranch matched wrong source")
	}
	if FindingHasFixedVersionBranch(finding, "9.9.9", "osv") {
		t.Fatal("FindingHasFixedVersionBranch matched wrong version")
	}
	versions := RemediationBranchVersions(finding.FixedVersionBranches)
	if !versions["1.3.0"] || !versions["2.0.1"] {
		t.Fatalf("RemediationBranchVersions = %v, want trimmed 1.3.0 and 2.0.1", versions)
	}
	remediation := scfinding.SupplyChainImpactRemediation{
		MissingEvidence: []string{" runtime proof ", "sbom"},
	}
	if !ContainsRemediationMissingEvidence(remediation, "runtime proof") {
		t.Fatal("ContainsRemediationMissingEvidence missed a trimmed entry")
	}
	if ContainsRemediationMissingEvidence(remediation, "lockfile") {
		t.Fatal("ContainsRemediationMissingEvidence matched an absent entry")
	}
}

func runSubtestFailed(fn func(sub *testing.T)) bool {
	var sub testing.T
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(&sub)
	}()
	<-done
	return sub.Failed()
}

func TestAssertRetractedOffersNoFixAcceptsCleanFindings(t *testing.T) {
	t.Parallel()

	// A live finding may offer a fix; a retracted one may not. Both shapes
	// below are clean, so the assertion must stay quiet.
	live := sampleFinding()
	retracted := sampleFinding()
	retracted.FixedVersion = ""
	retracted.FixedVersionBranches = nil
	retracted.AdvisoryRetraction = &scfinding.AdvisoryRetraction{ReasonCode: "rejected"}
	AssertRetractedOffersNoFix(t, []scfinding.SupplyChainImpactFinding{live, retracted})

	// Retracted finding offering a fixed version or fixed-version branch must fail.
	badFixed := retracted
	badFixed.FixedVersion = "1.3.0"
	if !runSubtestFailed(func(sub *testing.T) { AssertRetractedOffersNoFix(sub, []scfinding.SupplyChainImpactFinding{badFixed}) }) {
		t.Fatal("AssertRetractedOffersNoFix did not fail on retracted finding with FixedVersion")
	}
	badBranch := retracted
	badBranch.FixedVersionBranches = []scfinding.FixedVersionBranch{{Version: "1.3.0", Source: "osv"}}
	if !runSubtestFailed(func(sub *testing.T) { AssertRetractedOffersNoFix(sub, []scfinding.SupplyChainImpactFinding{badBranch}) }) {
		t.Fatal("AssertRetractedOffersNoFix did not fail on retracted finding with FixedVersionBranches")
	}
}

func TestAssertionHelpersRejectMismatches(t *testing.T) {
	t.Parallel()

	finding := sampleFinding()
	if !runSubtestFailed(func(sub *testing.T) {
		AssertSupplyChainImpactStatus(sub, finding, scfinding.SupplyChainImpactNotAffectedKnownFixed)
	}) {
		t.Fatal("AssertSupplyChainImpactStatus did not fail on wrong status")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		AssertVendorLineVerdict(sub, finding, scfinding.SupplyChainImpactNotAffectedKnownFixed, "exact_version_match")
	}) {
		t.Fatal("AssertVendorLineVerdict did not fail on wrong status")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		AssertVendorLineVerdict(sub, finding, scfinding.SupplyChainImpactAffectedExact, "wrong_reason")
	}) {
		t.Fatal("AssertVendorLineVerdict did not fail on wrong reason")
	}
	nilReach := finding
	nilReach.Reachability = nil
	if !runSubtestFailed(func(sub *testing.T) {
		AssertSupplyChainReachability(sub, nilReach, scfinding.SupplyChainReachabilityReachable, "govulncheck", "symbol")
	}) {
		t.Fatal("AssertSupplyChainReachability did not fail on nil reachability")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		AssertSupplyChainReachability(sub, finding, scfinding.SupplyChainReachabilityNotCalled, "govulncheck", "symbol")
	}) {
		t.Fatal("AssertSupplyChainReachability did not fail on wrong state")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		AssertSupplyChainReachability(sub, finding, scfinding.SupplyChainReachabilityReachable, "other-source", "symbol")
	}) {
		t.Fatal("AssertSupplyChainReachability did not fail on wrong source")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		AssertSupplyChainReachability(sub, finding, scfinding.SupplyChainReachabilityReachable, "govulncheck", "other-evidence")
	}) {
		t.Fatal("AssertSupplyChainReachability did not fail on wrong evidence")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		WantReachability(sub, nilReach, scfinding.SupplyChainReachabilityReachable, "reachable")
	}) {
		t.Fatal("WantReachability did not fail on nil reachability")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		WantReachability(sub, finding, scfinding.SupplyChainReachabilityNotCalled, "reachable")
	}) {
		t.Fatal("WantReachability did not fail on wrong state")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		WantReachability(sub, finding, scfinding.SupplyChainReachabilityReachable, "unreachable")
	}) {
		t.Fatal("WantReachability did not fail on wrong runtime")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		_ = OneRecordFinding(sub, nil)
	}) {
		t.Fatal("OneRecordFinding did not fail on empty slice")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		_ = OneRecordFinding(sub, []scfinding.SupplyChainImpactFinding{finding, finding})
	}) {
		t.Fatal("OneRecordFinding did not fail on length 2")
	}
	if !runSubtestFailed(func(sub *testing.T) {
		_ = SupplyChainImpactFindingForDigest(sub, []scfinding.SupplyChainImpactFinding{finding}, "sha256:missing")
	}) {
		t.Fatal("SupplyChainImpactFindingForDigest did not fail on missing digest")
	}
}
