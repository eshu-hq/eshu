// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestSupplyChainImpactPriorityModelScoresRequiredSignals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		envelopes  []facts.Envelope
		cveID      string
		wantBucket string
		wantCodes  []string
	}{
		{
			name: "high CVSS",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFactWithDates(
					"cve-high-cvss",
					"CVE-2026-1001",
					9.8,
					"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
					"2026-05-01T00:00:00Z",
					"2026-05-10T00:00:00Z",
				),
				testutil.VulnerabilityAffectedPackageFact("affected-high-cvss", "CVE-2026-1001", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
				testutil.PackageConsumptionFactWithChain("consume-high-cvss", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"example"}, 1, true),
			},
			cveID:      "CVE-2026-1001",
			wantBucket: "critical",
			wantCodes: []string{
				"advisory_age_recent",
				"cvss_v3_critical",
				"direct_dependency",
				"exact_version_evidence",
				"fixed_version_available",
			},
		},
		{
			name: "CVSS v4",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFactWithDates(
					"cve-cvss-v4",
					"CVE-2026-1006",
					9.1,
					"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H",
					"2026-05-01T00:00:00Z",
					"2026-05-10T00:00:00Z",
				),
				testutil.VulnerabilityAffectedPackageFact("affected-cvss-v4", "CVE-2026-1006", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.PackageConsumptionFactWithChain("consume-cvss-v4", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"example"}, 1, true),
			},
			cveID:      "CVE-2026-1006",
			wantBucket: "high",
			wantCodes:  []string{"cvss_v4_critical"},
		},
		{
			name: "high EPSS",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-high-epss", "CVE-2026-1002", 4.3),
				testutil.VulnerabilityAffectedPackageFact("affected-high-epss", "CVE-2026-1002", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.VulnerabilityEPSSFact("epss-high", "CVE-2026-1002", "0.72", "0.99"),
				testutil.PackageConsumptionFactWithChain("consume-high-epss", testutil.PackageID, testutil.RepositoryID, "1.2.3", []string{"example"}, 1, true),
			},
			cveID:      "CVE-2026-1002",
			wantBucket: "high",
			wantCodes:  []string{"epss_high", "epss_percentile_high"},
		},
		{
			name: "KEV listed",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-kev", "CVE-2026-1003", 5.0),
				testutil.VulnerabilityAffectedPackageFact("affected-kev", "CVE-2026-1003", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.VulnerabilityKEVFact("kev-listed", "CVE-2026-1003"),
				testutil.PackageConsumptionFactWithRange("consume-kev", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
			},
			cveID:      "CVE-2026-1003",
			wantBucket: "high",
			wantCodes:  []string{"cisa_kev"},
		},
		{
			name: "runtime reachable image",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-runtime", "CVE-2026-1004", 6.8),
				testutil.VulnerabilityAffectedPackageFact("affected-runtime", "CVE-2026-1004", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.SBOMComponentImpactFact("component-runtime", "doc-runtime", testutil.ImpactPURL),
				testutil.SBOMAttachmentImpactFact("attachment-runtime", "doc-runtime", testutil.ImpactSubjectDigest),
				testutil.ContainerImageIdentityImpactFact("image-runtime", testutil.ImpactSubjectDigest, testutil.RepositoryID),
			},
			cveID:      "CVE-2026-1004",
			wantBucket: "high",
			wantCodes:  []string{"runtime_reachable", "sbom_image_evidence"},
		},
		{
			name: "deployed workload evidence",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-workload", "CVE-2026-1005", 7.1),
				testutil.VulnerabilityAffectedPackageFact("affected-workload", "CVE-2026-1005", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.SBOMComponentImpactFact("component-workload", "doc-workload", testutil.ImpactPURL),
				testutil.SBOMAttachmentImpactFact("attachment-workload", "doc-workload", testutil.ImpactSubjectDigest),
				testutil.ContainerImageIdentityImpactFactWithOutcome(
					"image-workload",
					testutil.ImpactSubjectDigest,
					testutil.RepositoryID,
					"registry.example/api@"+testutil.ImpactSubjectDigest,
					string(reducercontract.ContainerImageIdentityExactDigest),
				),
				testutil.CICDRunCorrelationImpactFact(
					"deploy-workload",
					testutil.ImpactSubjectDigest,
					"registry.example/api@"+testutil.ImpactSubjectDigest,
					testutil.RepositoryID,
					"prod",
					string(cicdrun.CICDRunCorrelationExact),
				),
				testutil.ServiceCatalogCorrelationImpactFact(
					"catalog-workload",
					testutil.RepositoryID,
					"service:api",
					"workload:api",
					string(servicecatalog.ServiceCatalogCorrelationExact),
					"matches",
					false,
				),
			},
			cveID:      "CVE-2026-1005",
			wantBucket: "high",
			wantCodes:  []string{"deployed_workload_evidence"},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			finding := findingtest.SupplyChainImpactFindingsByCVE(scevaluate.BuildSupplyChainImpactFindings(tc.envelopes))[tc.cveID]
			if finding.PriorityBucket != tc.wantBucket {
				t.Fatalf("PriorityBucket = %q, want %q for %#v", finding.PriorityBucket, tc.wantBucket, finding)
			}
			if finding.PriorityScore <= 0 {
				t.Fatalf("PriorityScore = %d, want positive score", finding.PriorityScore)
			}
			for _, code := range tc.wantCodes {
				if !slices.Contains(finding.PriorityReasonCodes, code) {
					t.Fatalf("PriorityReasonCodes = %#v, want %q", finding.PriorityReasonCodes, code)
				}
			}
			if len(finding.PriorityContributions) == 0 {
				t.Fatal("PriorityContributions = nil, want explainable contributions")
			}
			if slices.Contains(finding.PriorityReasonCodes, "advisory_retracted") ||
				strings.Contains(finding.PriorityReason, "advisory retracted") {
				t.Fatalf("unretracted finding reads as retracted: %v %q", finding.PriorityReasonCodes, finding.PriorityReason)
			}
		})
	}
}

func TestSupplyChainImpactPriorityModelPenalizesLowerRiskInputsWithoutChangingImpactTruth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		envelopes  []facts.Envelope
		cveID      string
		wantStatus scfinding.SupplyChainImpactStatus
		wantBucket string
		wantCodes  []string
	}{
		{
			name: "dev-only dependency",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-dev", "CVE-2026-2001", 9.8),
				testutil.VulnerabilityAffectedPackageFact("affected-dev", "CVE-2026-2001", testutil.PackageID, "npm", "example", "1.2.3", ""),
				packageConsumptionFactWithScope("consume-dev", testutil.PackageID, testutil.RepositoryID, "1.2.3", "dev"),
			},
			cveID:      "CVE-2026-2001",
			wantStatus: scfinding.SupplyChainImpactAffectedExact,
			wantBucket: "medium",
			wantCodes:  []string{"dependency_scope_dev", "exact_version_evidence"},
		},
		{
			name: "known fixed",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-fixed", "CVE-2026-2002", 9.8),
				testutil.VulnerabilityAffectedPackageFact("affected-fixed", "CVE-2026-2002", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
				testutil.PackageConsumptionFactWithRange("consume-fixed", testutil.PackageID, testutil.RepositoryID, "1.3.0"),
			},
			cveID:      "CVE-2026-2002",
			wantStatus: scfinding.SupplyChainImpactNotAffectedKnownFixed,
			wantBucket: "low",
			wantCodes:  []string{"observed_version_known_fixed", "fixed_version_available"},
		},
		{
			name: "missing exact version evidence stays possibly affected",
			envelopes: []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-missing", "CVE-2026-2003", 9.8),
				testutil.VulnerabilityAffectedPackageFact("affected-missing", "CVE-2026-2003", testutil.PackageID, "npm", "example", "1.2.3", ""),
				testutil.PackageConsumptionFactWithRange("consume-missing", testutil.PackageID, testutil.RepositoryID, "^1.2.0"),
			},
			cveID:      "CVE-2026-2003",
			wantStatus: scfinding.SupplyChainImpactPossiblyAffected,
			wantBucket: "high",
			wantCodes:  []string{"range_only_version_evidence", "missing_evidence_present"},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			finding := findingtest.SupplyChainImpactFindingsByCVE(scevaluate.BuildSupplyChainImpactFindings(tc.envelopes))[tc.cveID]
			findingtest.AssertSupplyChainImpactStatus(t, finding, tc.wantStatus)
			if finding.PriorityBucket != tc.wantBucket {
				t.Fatalf("PriorityBucket = %q, want %q for %#v", finding.PriorityBucket, tc.wantBucket, finding)
			}
			for _, code := range tc.wantCodes {
				if !slices.Contains(finding.PriorityReasonCodes, code) {
					t.Fatalf("PriorityReasonCodes = %#v, want %q", finding.PriorityReasonCodes, code)
				}
			}
		})
	}
}

func packageConsumptionFactWithScope(
	factID string,
	packageID string,
	repositoryID string,
	dependencyRange string,
	dependencyScope string,
) facts.Envelope {
	envelope := testutil.PackageConsumptionFactWithRange(factID, packageID, repositoryID, dependencyRange)
	envelope.Payload["dependency_scope"] = dependencyScope
	return envelope
}
