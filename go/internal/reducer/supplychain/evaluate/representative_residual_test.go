// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// TestJoinedRowWithNoDerivableFamilyStaysVisible pins the residual of the
// unsupported-matcher exemption (#9990) after #10034 item 2 emptied it: the
// fact joins an installed row and no purl names a version family, so the
// family is the row's (dpkg) and the version is compared under it. The fact
// carries no purl, so its line is unreadable and it holds no release
// evidence: the dpkg matcher reads os_release_unverified (#9945). The row is
// an owned anchor and the advisory names the package, so the finding stays,
// marked unverified.
// The join meets on the row's own package id, so an os:// id joins an os:// row. That
// is a synthetic row, because no collector writes an os:// purl; the next test holds the
// same id against a purl-keyed row.
func TestJoinedRowWithNoDerivableFamilyStaysVisible(t *testing.T) {
	t.Parallel()
	osRow := testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()
	osRow.Payload["purl"] = "os://ubuntu/curl@" + testutil.RepJoinVersion
	for _, tc := range []struct {
		name, packageID string
		row             facts.Envelope
	}{
		{"purl package id", testutil.RepJoinPackageID, testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()},
		{"os package id", "os://ubuntu/curl", osRow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5),
				testutil.RepJoinNoPURLFact(tc.packageID),
				tc.row,
			})
			if len(findings) != 1 {
				t.Fatalf("findings = %d, want 1: %#v", len(findings), findings)
			}
			got := findings[0]
			if got.Status != scfinding.SupplyChainImpactPossiblyAffected || got.MatchReason != version.SupplyChainVersionReasonOSReleaseUnverified {
				t.Fatalf("verdict = %s/%s, want possibly_affected/os_release_unverified", got.Status, got.MatchReason)
			}
			if !slices.Contains(got.EvidencePath, chain.VulnerabilityOSPackageFactKind) {
				t.Fatalf("evidence path %v, want the installed row on it", got.EvidencePath)
			}
			if len(got.MissingEvidence) == 0 {
				t.Fatal("missing evidence is empty, want the matcher reported missing")
			}
		})
	}
}

// TestOSPackageIDWithNoPURLDoesNotJoinAPURLKeyedRow pins the limit of that residual:
// installed rows are keyed by their purl, so an os:// id with no purl meets nothing,
// yields no finding, and is counted, not silent. The count is no_joinable_identity,
// not no_installed_row: the identity can meet no row even when the package is
// installed (#10034 item 3).
func TestOSPackageIDWithNoPURLDoesNotJoinAPURLKeyedRow(t *testing.T) {
	t.Parallel()
	findings, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5),
		testutil.RepJoinNoPURLFact("os://ubuntu/curl"),
		testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope(),
	})
	if err != nil {
		t.Fatalf("build findings: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %d, want 0: %#v", len(findings), findings)
	}
	want := map[evaluate.OsRepresentativeOutcomeKey]int{{Vendor: "ubuntu", Outcome: evaluate.OsRepresentativeNoJoinableIdentity}: 1}
	if !maps.Equal(stats.OsRepresentativeOutcomes, want) {
		t.Fatalf("outcomes = %v, want %v", stats.OsRepresentativeOutcomes, want)
	}
}

// TestBlankEcosystemFactWithNoOSEvidenceIsStillDropped pins the other side of the
// exemption: a blank-ecosystem fact with no OS purl and no installed row has no
// version matcher and nothing to stand on, so the consumer alone does not keep it,
// as on the base.
func TestBlankEcosystemFactWithNoOSEvidenceIsStillDropped(t *testing.T) {
	t.Parallel()
	const packageID = "pkg:npm/example"
	findings := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-9990", testutil.VendorLineCVE, 7.5),
		{FactID: "affected-blank", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
			"cve_id": testutil.VendorLineCVE, "advisory_id": "NVD-9990", "source": "nvd",
			"package_id": packageID, "package_name": "example", "affected_versions": []any{"1.0.0"},
		}},
		testutil.PackageConsumptionFactWithRange("consume-9990", packageID, "repository:r_9990", "1.0.0"),
		testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope(),
	})
	if len(findings) != 0 {
		t.Fatalf("findings = %d, want 0: %#v", len(findings), findings)
	}
}
