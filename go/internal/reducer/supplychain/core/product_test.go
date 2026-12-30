// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func TestBuildSupplyChainImpactFindingsSkipsProductOnlyEvidenceWithoutOwnedSBOM(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-product", "CVE-2026-0100", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-0100",
			testutil.ImpactProductCriteria,
			testutil.ImpactMatchCriteriaID,
			true,
		),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for product-only source intelligence: %#v", got, findings)
	}
}

func TestBuildSupplyChainImpactFindingsDerivesProductImpactFromSBOMCPE(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-product", "CVE-2026-0101", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-0101",
			testutil.ImpactProductCriteria,
			testutil.ImpactMatchCriteriaID,
			true,
		),
		testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedDerived)
	if got.Confidence != "derived_product" {
		t.Fatalf("Confidence = %q, want derived_product", got.Confidence)
	}
	if got.RuntimeReachability != "image_sbom" {
		t.Fatalf("RuntimeReachability = %q, want image_sbom", got.RuntimeReachability)
	}
	if got.SubjectDigest != testutil.ImpactSubjectDigest {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, testutil.ImpactSubjectDigest)
	}
	if got.RepositoryID != testutil.RepositoryID {
		t.Fatalf("RepositoryID = %q, want %q", got.RepositoryID, testutil.RepositoryID)
	}
	if got.ObservedVersion != "1.4.2" {
		t.Fatalf("ObservedVersion = %q, want 1.4.2 from SBOM component", got.ObservedVersion)
	}
	for _, want := range []string{
		chain.VulnerabilityAffectedProductFactKind,
		chain.SBOMComponentFactKind,
		reducercontract.SBOMAttestationAttachmentFactKind,
		reducercontract.ContainerImageIdentityFactKind,
	} {
		if !strings.Contains(strings.Join(got.EvidencePath, " -> "), want) {
			t.Fatalf("EvidencePath = %#v, want %q", got.EvidencePath, want)
		}
	}
}

func TestBuildSupplyChainImpactFindingsSkipsNonVulnerableNVDProductCriteria(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-product", "CVE-2026-0105", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-0105",
			testutil.ImpactProductCriteria,
			testutil.ImpactMatchCriteriaID,
			false,
		),
		testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 for non-vulnerable product evidence: %#v", got, findings)
	}
}

func TestSupplyChainImpactFilterSkipsNonVulnerableProductCriteria(t *testing.T) {
	t.Parallel()

	filter := evidence.SupplyChainImpactFilter([]facts.Envelope{
		testutil.VulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-0106",
			testutil.ImpactProductCriteria,
			testutil.ImpactMatchCriteriaID,
			false,
		),
	})

	if got, want := strings.Join(filter.CVEIDs, ","), "CVE-2026-0106"; got != want {
		t.Fatalf("CVEIDs = %q, want %q", got, want)
	}
	if got := strings.Join(filter.ProductCriteria, ","); got != "" {
		t.Fatalf("ProductCriteria = %q, want blank for non-vulnerable product evidence", got)
	}
}

func TestBuildSupplyChainImpactFindingsRanksPackageEvidenceAboveProductEvidence(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-product", "CVE-2026-0102", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-1",
			"CVE-2026-0102",
			testutil.ImpactProductCriteria,
			testutil.ImpactMatchCriteriaID,
			true,
		),
		testutil.VulnerabilityAffectedPackageFact(
			"affected-1",
			"CVE-2026-0102",
			testutil.PackageID,
			"npm",
			"example",
			"1.2.3",
			"1.3.0",
		),
		testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedExact)
	if got.ProductCriteria != "" {
		t.Fatalf("ProductCriteria = %q, want blank when package evidence wins", got.ProductCriteria)
	}
	if !strings.Contains(strings.Join(got.EvidencePath, " -> "), chain.VulnerabilityAffectedPackageFactKind) {
		t.Fatalf("EvidencePath = %#v, want affected_package evidence", got.EvidencePath)
	}
}

func TestSupplyChainImpactHandlerLoadsActiveCPEEvidenceForProductFacts(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-product", "CVE-2026-0103", 8.6),
			testutil.VulnerabilityAffectedProductFact(
				"product-1",
				"CVE-2026-0103",
				testutil.ImpactProductCriteria,
				testutil.ImpactMatchCriteriaID,
				true,
			),
		},
		active: []facts.Envelope{
			testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
			testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
			testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "vuln-intel://nvd/CVE-2026-0103",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if got, want := strings.Join(loader.filters[0].ProductCriteria, ","), testutil.ImpactProductCriteria; got != want {
		t.Fatalf("active product criteria = %q, want %q", got, want)
	}
	if result.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", result.CanonicalWrites)
	}
	got := writer.write.Findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedDerived)
}

func TestSupplyChainImpactStableFactKeyIncludesProductCriteria(t *testing.T) {
	t.Parallel()

	write := SupplyChainImpactWrite{
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
	}
	left := scwriter.SupplyChainImpactStableFactKey(write, SupplyChainImpactFinding{
		CVEID:           "CVE-2026-0104",
		ProductCriteria: "cpe:2.3:a:example:left:1.0:*:*:*:*:*:*:*",
		MatchCriteriaID: "left-match",
	})
	right := scwriter.SupplyChainImpactStableFactKey(write, SupplyChainImpactFinding{
		CVEID:           "CVE-2026-0104",
		ProductCriteria: "cpe:2.3:a:example:right:1.0:*:*:*:*:*:*:*",
		MatchCriteriaID: "right-match",
	})
	if left == right {
		t.Fatalf("stable fact keys collapsed distinct product criteria: %q", left)
	}
	if !strings.Contains(left, ":cpe:2.3:a:example:left:1.0:*:*:*:*:*:*:*:") {
		t.Fatalf("stable fact key = %q, want product criteria identity segment", left)
	}
}
