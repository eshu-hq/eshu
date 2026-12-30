// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	scadvisory "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// These tests prove that supply-chain impact admission preserves per-source
// advisory provenance instead of flattening severity, fixed-version, and
// range truth into anonymous fields.
//
// The reducer must:
//
//   - select one severity using a documented per-ecosystem priority and
//     report the selected source;
//   - keep every other source's severity as an alternate;
//   - keep every source's fixed-version branches with the originating source;
//   - record the source-update timestamp for each contributing source;
//   - exclude withdrawn advisories from selection while still listing them;
//   - prefer a vendor advisory over upstream NVD for vendor ecosystems.

func TestSupplyChainCVEGroupRepresentativeUsesSourcePriority(t *testing.T) {
	t.Parallel()

	group := scadvisory.SupplyChainCVEGroup{
		CveID: "CVE-2026-4242",
		Observations: []supplychainmodel.ImpactCVE{
			{
				CVEID:       "CVE-2026-4242",
				Source:      "osv",
				AdvisoryID:  "GHSA-withdrawn",
				FactID:      "fact-001",
				WithdrawnAt: "2026-05-24T10:00:00Z",
			},
			{
				CVEID:      "CVE-2026-4242",
				Source:     "nvd",
				AdvisoryID: "CVE-2026-4242",
				FactID:     "fact-002",
			},
			{
				CVEID:      "CVE-2026-4242",
				Source:     "osv",
				AdvisoryID: "OSV-2026-4242",
				FactID:     "fact-003",
			},
		},
	}

	representative := group.Representative()
	if representative.Source != "osv" {
		t.Fatalf("representative source = %q, want osv priority over nvd while skipping withdrawn ghsa", representative.Source)
	}
	if representative.FactID != "fact-003" {
		t.Fatalf("representative factID = %q, want fact-003", representative.FactID)
	}
}

func TestAdvisorySourcePriorityDoesNotAllocate(t *testing.T) {
	allocations := testing.AllocsPerRun(1000, func() {
		_ = scadvisory.AdvisorySourcePriority("npm", "ghsa")
		_ = scadvisory.AdvisorySourcePriority("rpm", "redhat")
		_ = scadvisory.AdvisorySourcePriority("rpm", "nvd")
	})
	if allocations != 0 {
		t.Fatalf("advisorySourcePriority allocations = %v, want 0", allocations)
	}
}

func TestSupplyChainImpactPreservesGHSAvsNVDSeveritySources(t *testing.T) {
	t.Parallel()

	ghsa := testutil.VulnerabilityCVEFactWithProvenance(
		"ghsa-cve",
		"CVE-2026-7777",
		"osv",
		"GHSA-test-1",
		9.8,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		"CRITICAL",
		"2026-05-20T12:00:00Z",
	)
	nvd := testutil.VulnerabilityCVEFactWithProvenance(
		"nvd-cve",
		"CVE-2026-7777",
		"nvd",
		"CVE-2026-7777",
		5.5,
		"CVSS:3.1/AV:N/AC:L/PR:L/UI:R/S:U/C:L/I:L/A:N",
		"MEDIUM",
		"2026-05-18T09:00:00Z",
	)
	pkg := testutil.VulnerabilityAffectedPackageFactWithSource(
		"ghsa-affected",
		"CVE-2026-7777",
		"osv",
		"GHSA-test-1",
		"npm://registry.npmjs.org/parse-server",
		"npm",
		"parse-server",
		"5.4.0",
		"5.4.1",
	)
	consume := testutil.PackageConsumptionFactWithRange("consume-1", "npm://registry.npmjs.org/parse-server", testutil.RepositoryID, "5.4.0")

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{ghsa, nvd, pkg, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1 consolidated finding (GHSA + NVD must collapse to one provenance row)", len(findings))
	}
	finding := findings[0]
	if finding.SeveritySource != "ghsa" {
		t.Fatalf("SeveritySource = %q, want ghsa (npm priority)", finding.SeveritySource)
	}
	if finding.CVSSScore != 9.8 {
		t.Fatalf("CVSSScore = %v, want 9.8 from selected GHSA source", finding.CVSSScore)
	}
	if finding.SeverityLabel != "CRITICAL" {
		t.Fatalf("SeverityLabel = %q, want CRITICAL from GHSA", finding.SeverityLabel)
	}
	if !findingtest.FindingHasAlternateSeverity(finding, "nvd", 5.5) {
		t.Fatalf("AlternateSeverities missing nvd=5.5: %#v", finding.AlternateSeverities)
	}
	if findingtest.FindingHasAlternateSeverity(finding, "ghsa", 9.8) {
		t.Fatalf("AlternateSeverities should not include the selected source: %#v", finding.AlternateSeverities)
	}
	if !findingtest.FindingHasAdvisorySource(finding, "ghsa", "GHSA-test-1", "2026-05-20T12:00:00Z") {
		t.Fatalf("AdvisorySources missing ghsa observation with update timestamp: %#v", finding.AdvisorySources)
	}
	if !findingtest.FindingHasAdvisorySource(finding, "nvd", "CVE-2026-7777", "2026-05-18T09:00:00Z") {
		t.Fatalf("AdvisorySources missing nvd observation with update timestamp: %#v", finding.AdvisorySources)
	}
}

func TestSupplyChainImpactVendorAdvisoryOverridesUpstream(t *testing.T) {
	t.Parallel()

	// Vendor advisory (Red Hat) for an OS-vendor ecosystem must beat upstream
	// NVD severity because vendor backports change applicability.
	vendor := testutil.VulnerabilityCVEFactWithProvenance(
		"redhat-cve",
		"CVE-2026-8888",
		"redhat",
		"RHSA-2026:1234",
		7.0,
		"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H",
		"HIGH",
		"2026-05-19T08:00:00Z",
	)
	nvd := testutil.VulnerabilityCVEFactWithProvenance(
		"nvd-cve",
		"CVE-2026-8888",
		"nvd",
		"CVE-2026-8888",
		9.8,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		"CRITICAL",
		"2026-05-15T10:00:00Z",
	)
	pkg := testutil.VulnerabilityAffectedPackageFactWithSource(
		"redhat-affected",
		"CVE-2026-8888",
		"redhat",
		"RHSA-2026:1234",
		"rpm://access.redhat.com/openssl",
		"rpm",
		"openssl",
		"1.1.1k-1",
		"1.1.1k-2.el8_5",
	)
	upstream := testutil.VulnerabilityAffectedPackageFactWithSource(
		"nvd-affected",
		"CVE-2026-8888",
		"nvd",
		"CVE-2026-8888",
		"rpm://access.redhat.com/openssl",
		"rpm",
		"openssl",
		"1.1.1k-1",
		"3.0.0",
	)
	consume := testutil.PackageConsumptionFactWithRange("consume-1", "rpm://access.redhat.com/openssl", testutil.RepositoryID, "1.1.1k-1")

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{vendor, nvd, pkg, upstream, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1 consolidated finding", len(findings))
	}
	finding := findings[0]
	if finding.SeveritySource != "redhat" {
		t.Fatalf("SeveritySource = %q, want redhat (vendor override for rpm)", finding.SeveritySource)
	}
	if finding.FixedVersionSource != "redhat" {
		t.Fatalf("FixedVersionSource = %q, want redhat (vendor backport branch wins for rpm)", finding.FixedVersionSource)
	}
	if finding.FixedVersion != "1.1.1k-2.el8_5" {
		t.Fatalf("FixedVersion = %q, want vendor backport version", finding.FixedVersion)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "1.1.1k-2.el8_5", "redhat") {
		t.Fatalf("FixedVersionBranches missing vendor branch: %#v", finding.FixedVersionBranches)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "3.0.0", "nvd") {
		t.Fatalf("FixedVersionBranches missing upstream branch: %#v", finding.FixedVersionBranches)
	}
}

func TestSupplyChainImpactFallsBackWhenSelectedSourceLacksSeverity(t *testing.T) {
	t.Parallel()

	// GHSA outranks NVD for npm, but if GHSA does not publish a CVSS score
	// the reducer must fall back to the next-best source rather than
	// silently emit a zero severity.
	ghsaNoSeverity := testutil.VulnerabilityCVEFactWithProvenance(
		"ghsa-cve",
		"CVE-2026-9999",
		"osv",
		"GHSA-empty",
		0,
		"",
		"",
		"2026-05-22T12:00:00Z",
	)
	nvd := testutil.VulnerabilityCVEFactWithProvenance(
		"nvd-cve",
		"CVE-2026-9999",
		"nvd",
		"CVE-2026-9999",
		7.2,
		"CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:H/I:H/A:H",
		"HIGH",
		"2026-05-21T10:00:00Z",
	)
	pkg := testutil.VulnerabilityAffectedPackageFactWithSource(
		"ghsa-affected",
		"CVE-2026-9999",
		"osv",
		"GHSA-empty",
		"npm://registry.npmjs.org/example",
		"npm",
		"example",
		"1.2.3",
		"1.2.4",
	)
	consume := testutil.PackageConsumptionFactWithRange("consume-1", "npm://registry.npmjs.org/example", testutil.RepositoryID, "1.2.3")

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{ghsaNoSeverity, nvd, pkg, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := findings[0]
	if finding.SeveritySource != "nvd" {
		t.Fatalf("SeveritySource = %q, want nvd fallback when ghsa has no severity", finding.SeveritySource)
	}
	if finding.CVSSScore != 7.2 {
		t.Fatalf("CVSSScore = %v, want 7.2 from nvd fallback", finding.CVSSScore)
	}
	if !findingtest.FindingHasAdvisorySource(finding, "ghsa", "GHSA-empty", "2026-05-22T12:00:00Z") {
		t.Fatalf("AdvisorySources missing ghsa observation even when not selected: %#v", finding.AdvisorySources)
	}
}

func TestSupplyChainImpactExcludesWithdrawnAdvisoryFromSelection(t *testing.T) {
	t.Parallel()

	// A withdrawn advisory must not be selected for severity or
	// fixed-version, but its observation (with withdrawn_at) must remain
	// visible so operators can see why it was excluded.
	withdrawn := testutil.VulnerabilityCVEFactWithdrawn(
		"ghsa-withdrawn",
		"CVE-2026-1010",
		"osv",
		"GHSA-withdrawn",
		9.0,
		"CRITICAL",
		"2026-05-10T12:00:00Z",
		"2026-05-22T08:00:00Z",
	)
	nvd := testutil.VulnerabilityCVEFactWithProvenance(
		"nvd-cve",
		"CVE-2026-1010",
		"nvd",
		"CVE-2026-1010",
		6.4,
		"CVSS:3.1/AV:N/AC:H/PR:L/UI:R/S:U/C:H/I:H/A:N",
		"MEDIUM",
		"2026-05-18T10:00:00Z",
	)
	pkg := testutil.VulnerabilityAffectedPackageFactWithSource(
		"nvd-affected",
		"CVE-2026-1010",
		"nvd",
		"CVE-2026-1010",
		"npm://registry.npmjs.org/widget",
		"npm",
		"widget",
		"1.0.0",
		"1.0.1",
	)
	consume := testutil.PackageConsumptionFactWithRange("consume-1", "npm://registry.npmjs.org/widget", testutil.RepositoryID, "1.0.0")

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{withdrawn, nvd, pkg, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := findings[0]
	if finding.SeveritySource != "nvd" {
		t.Fatalf("SeveritySource = %q, want nvd (withdrawn ghsa must be excluded)", finding.SeveritySource)
	}
	if !findingtest.FindingHasAdvisorySource(finding, "ghsa", "GHSA-withdrawn", "2026-05-10T12:00:00Z") {
		t.Fatalf("AdvisorySources should still list withdrawn ghsa observation: %#v", finding.AdvisorySources)
	}
	for _, advisory := range finding.AdvisorySources {
		if advisory.Source == "ghsa" && advisory.WithdrawnAt == "" {
			t.Fatalf("withdrawn ghsa observation missing WithdrawnAt: %#v", advisory)
		}
	}
}

func TestSupplyChainImpactPreservesMultipleFixedVersionBranches(t *testing.T) {
	t.Parallel()

	// One source publishes two fixed-version branches (stable + prerelease);
	// another source publishes only the stable branch. Both branches must
	// appear in FixedVersionBranches with the originating source.
	ghsa := testutil.VulnerabilityCVEFactWithProvenance(
		"ghsa-cve",
		"CVE-2026-2020",
		"osv",
		"GHSA-multi",
		8.5,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N",
		"HIGH",
		"2026-05-24T09:00:00Z",
	)
	osvFact := testutil.VulnerabilityCVEFactWithProvenance(
		"osv-cve",
		"CVE-2026-2020",
		"osv",
		"OSV-2026-99",
		8.4,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N",
		"HIGH",
		"2026-05-24T08:00:00Z",
	)
	ghsaPkg := testutil.VulnerabilityAffectedPackageMultiFixed(
		"ghsa-affected",
		"CVE-2026-2020",
		"osv",
		"GHSA-multi",
		"npm://registry.npmjs.org/parse-server",
		"npm",
		"parse-server",
		[]string{"8.6.77"},
	)
	osvPkg := testutil.VulnerabilityAffectedPackageMultiFixed(
		"osv-affected",
		"CVE-2026-2020",
		"osv",
		"OSV-2026-99",
		"npm://registry.npmjs.org/parse-server",
		"npm",
		"parse-server",
		[]string{"8.6.77", "9.9.1-alpha.1"},
	)
	consume := testutil.PackageConsumptionFactWithRange("consume-1", "npm://registry.npmjs.org/parse-server", testutil.RepositoryID, "8.0.0")

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{ghsa, osvFact, ghsaPkg, osvPkg, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1 consolidated finding", len(findings))
	}
	finding := findings[0]
	if !findingtest.FindingHasFixedVersionBranch(finding, "8.6.77", "ghsa") {
		t.Fatalf("FixedVersionBranches missing 8.6.77@ghsa: %#v", finding.FixedVersionBranches)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "8.6.77", "osv") {
		t.Fatalf("FixedVersionBranches missing 8.6.77@osv: %#v", finding.FixedVersionBranches)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "9.9.1-alpha.1", "osv") {
		t.Fatalf("FixedVersionBranches missing 9.9.1-alpha.1@osv (osv-only branch): %#v", finding.FixedVersionBranches)
	}
	if finding.FixedVersionSource != "ghsa" {
		t.Fatalf("FixedVersionSource = %q, want ghsa (npm priority)", finding.FixedVersionSource)
	}
	if finding.FixedVersion != "8.6.77" {
		t.Fatalf("FixedVersion = %q, want 8.6.77", finding.FixedVersion)
	}
}

// TestProvenanceMultiLineFactLeavesScalarFixedVersionBlank proves #9430: after
// the #9421 satellite merge one affected_package fact can carry the sorted
// union of fixes across release lines (here guzzlehttp/psr7 lines fixed in
// 1.9.1 and 2.4.5). No single entry answers "the" fixed version without the
// observed version, so the selector must leave the scalar blank instead of
// publishing fixed_versions[0]. A scalar 1.9.1 would reach
// evaluateSupplyChainVersionMatch (index.go passes finding.FixedVersion) and
// flip the 2.0.5 install to "known fixed" through the 2.0.5 >= 1.9.1 compare.
func TestProvenanceMultiLineFactLeavesScalarFixedVersionBlank(t *testing.T) {
	t.Parallel()

	cve := testutil.VulnerabilityCVEFactWithProvenance(
		"psr7-cve",
		"CVE-2026-1111",
		"osv",
		"GHSA-psr7-multi",
		7.5,
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:N",
		"HIGH",
		"2026-05-20T12:00:00Z",
	)
	pkg := facts.Envelope{
		FactID:   "psr7-affected",
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":       "CVE-2026-1111",
			"advisory_id":  "GHSA-psr7-multi",
			"source":       "osv",
			"package_id":   "composer://packagist.org/guzzlehttp/psr7",
			"ecosystem":    "composer",
			"package_name": "guzzlehttp/psr7",
			"fixed_versions": []any{
				"1.9.1",
				"2.4.5",
			},
			"affected_ranges": []any{
				map[string]any{
					"type": "ECOSYSTEM",
					"events": []any{
						map[string]any{"introduced": "1.0.0"},
						map[string]any{"fixed": "1.9.1"},
					},
				},
				map[string]any{
					"type": "ECOSYSTEM",
					"events": []any{
						map[string]any{"introduced": "2.0.0"},
						map[string]any{"fixed": "2.4.5"},
					},
				},
			},
		},
	}
	consume := facts.Envelope{
		FactID:   "psr7-consume",
		FactKind: correlation.PackageConsumptionFactKind,
		Payload: map[string]any{
			"package_id":       "composer://packagist.org/guzzlehttp/psr7",
			"repository_id":    testutil.RepositoryID,
			"dependency_range": "2.0.5",
			"observed_version": "2.0.5",
			"dependency_path":  []any{"guzzlehttp/psr7"},
			"dependency_depth": 1,
		},
	}

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{cve, pkg, consume})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	finding := findings[0]
	if finding.FixedVersion != "" {
		t.Fatalf("FixedVersion = %q, want blank: a two-line fact must not feed fixed_versions[0] into the matcher", finding.FixedVersion)
	}
	if finding.Status == scfinding.SupplyChainImpactNotAffectedKnownFixed {
		t.Fatalf("status = %q, want no known-fixed verdict derived from a cross-line scalar", finding.Status)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "1.9.1", "ghsa") {
		t.Fatalf("FixedVersionBranches must keep the 1.x line: %#v", finding.FixedVersionBranches)
	}
	if !findingtest.FindingHasFixedVersionBranch(finding, "2.4.5", "ghsa") {
		t.Fatalf("FixedVersionBranches must keep the 2.x line: %#v", finding.FixedVersionBranches)
	}
}
