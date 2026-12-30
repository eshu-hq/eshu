// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// productScoredObservationFacts builds the SBOM-CPE product path for one CVE
// with the given CVE observations ahead of the shared product and SBOM
// evidence.
func productScoredObservationFacts(cves ...facts.Envelope) []facts.Envelope {
	out := append([]facts.Envelope(nil), cves...)
	return append(out,
		testutil.VulnerabilityAffectedProductFact("product-1", "CVE-2026-0110", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, true),
		testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	)
}

// R9 (eshu-hq/eshu#10717): the CVE List ranks 5, above NVD at 6, so an
// unscored cve_list row wins the product path's representative pick. The
// finding must still carry NVD's score, the way the package path's severity
// fallback finds it.
func TestProductFindingCarriesNVDScoreWhenCVEListRowIsUnscored(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings(productScoredObservationFacts(
		testutil.VulnerabilityCVEFactWithProvenance("cve-a-list", "CVE-2026-0110", "cve_list", "CVE-2026-0110", 0, "", "", "2026-02-01T00:00:00Z"),
		testutil.VulnerabilityCVEFactWithProvenance("cve-b-nvd", "CVE-2026-0110", "nvd", "CVE-2026-0110", 7.5, "", "HIGH", "2026-02-01T00:00:00Z"),
	))

	if len(findings) != 1 {
		t.Fatalf("len(findings) = %d, want 1: %#v", len(findings), findings)
	}
	if got := findings[0].CVSSScore; got != 7.5 {
		t.Fatalf("CVSSScore = %v, want NVD's 7.5 behind the unscored cve_list row", got)
	}
	if got := findings[0].SeverityLabel; got != "HIGH" {
		t.Fatalf("SeverityLabel = %q, want NVD's HIGH", got)
	}
	// The row that supplied the score is evidence of the finding.
	if !slices.Contains(findings[0].EvidenceFactIDs, "cve-b-nvd") {
		t.Fatalf("EvidenceFactIDs = %v, want cve-b-nvd, the row that supplied the score", findings[0].EvidenceFactIDs)
	}
}

// Taking the score from another observation must not move the finding's
// identity: advisory_id and the fact ids still come from the ranked
// representative, so finding_id and suppression matching stay stable.
func TestProductScoredObservationKeepsFindingIdentity(t *testing.T) {
	t.Parallel()

	listRow := testutil.VulnerabilityCVEFactWithProvenance("cve-a-list", "CVE-2026-0110", "cve_list", "CVE-2026-0110", 0, "", "", "2026-02-01T00:00:00Z")
	nvdRow := testutil.VulnerabilityCVEFactWithProvenance("cve-b-nvd", "CVE-2026-0110", "nvd", "CVE-2026-0110", 7.5, "", "HIGH", "2026-02-01T00:00:00Z")
	nvdRow.Payload["advisory_id"] = "NVD-ONLY-ADVISORY"

	withNVD := scevaluate.BuildSupplyChainImpactFindings(productScoredObservationFacts(listRow, nvdRow))
	listOnly := scevaluate.BuildSupplyChainImpactFindings(productScoredObservationFacts(listRow))
	if len(withNVD) != 1 || len(listOnly) != 1 {
		t.Fatalf("findings = %d and %d, want 1 each", len(withNVD), len(listOnly))
	}
	if withNVD[0].AdvisoryID != listOnly[0].AdvisoryID {
		t.Fatalf("AdvisoryID = %q, want the ranked representative's %q", withNVD[0].AdvisoryID, listOnly[0].AdvisoryID)
	}
	if got, want := writer.SupplyChainImpactFindingID(withNVD[0]), writer.SupplyChainImpactFindingID(listOnly[0]); got != want {
		t.Fatalf("finding id = %q, want unchanged %q", got, want)
	}
}

// A scored representative still decides alone: the fallback only fills a gap.
func TestProductScoredRepresentativeKeepsItsOwnScore(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings(productScoredObservationFacts(
		testutil.VulnerabilityCVEFactWithProvenance("cve-a-list", "CVE-2026-0110", "cve_list", "CVE-2026-0110", 9.1, "", "CRITICAL", "2026-02-01T00:00:00Z"),
		testutil.VulnerabilityCVEFactWithProvenance("cve-b-nvd", "CVE-2026-0110", "nvd", "CVE-2026-0110", 7.5, "", "HIGH", "2026-02-01T00:00:00Z"),
	))
	if len(findings) != 1 || findings[0].CVSSScore != 9.1 {
		t.Fatalf("findings = %#v, want one finding with the CNA's 9.1", findings)
	}
	ids := findings[0].EvidenceFactIDs
	if slices.Contains(ids, "cve-b-nvd") {
		t.Fatalf("EvidenceFactIDs = %v, want no NVD row: it supplied nothing", ids)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			t.Fatalf("EvidenceFactIDs = %v, want no duplicate %q", ids, id)
		}
		seen[id] = struct{}{}
	}
}

// A withdrawn scored row must not lend its score to the finding.
func TestProductScoredObservationIgnoresWithdrawnRow(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings(productScoredObservationFacts(
		testutil.VulnerabilityCVEFactWithProvenance("cve-a-list", "CVE-2026-0110", "cve_list", "CVE-2026-0110", 0, "", "", "2026-02-01T00:00:00Z"),
		testutil.VulnerabilityCVEFactWithdrawn("cve-b-nvd", "CVE-2026-0110", "nvd", "CVE-2026-0110", 7.5, "HIGH", "2026-02-01T00:00:00Z", "2026-03-01T00:00:00Z"),
	))
	if len(findings) != 1 || findings[0].CVSSScore != 0 {
		t.Fatalf("findings = %#v, want one finding with no score from a withdrawn row", findings)
	}
}
