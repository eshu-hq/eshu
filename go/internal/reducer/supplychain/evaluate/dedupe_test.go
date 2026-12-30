// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsDedupesPURLOnlyAffectedPackage(t *testing.T) {
	t.Parallel()

	purlOnlyAffected := affectedPackageWithPURLFact(
		"affected-purl-only",
		"CVE-2026-3176",
		"",
		testutil.CrossScopeAffectedPURL,
		"npm",
		"lodash",
		"4.17.11",
		"4.17.21",
	)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-3176", 8.0),
		affectedPackageWithPURLFact(
			"affected-canonical",
			"CVE-2026-3176",
			testutil.CrossScopeAffectedPackageID,
			testutil.CrossScopeAffectedPURL,
			"npm",
			"lodash",
			"4.17.11",
			"4.17.21",
		),
		purlOnlyAffected,
		testutil.SBOMComponentImpactFactWithPackageID("component-1", "doc-1", crossScopeComponentPURL, testutil.CrossScopeAffectedPackageID),
		testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	if got.PackageID != testutil.CrossScopeAffectedPackageID {
		t.Fatalf("PackageID = %q, want canonical package id %q", got.PackageID, testutil.CrossScopeAffectedPackageID)
	}
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "affected-canonical")
	testutil.AssertContainsString(t, got.EvidenceFactIDs, "affected-purl-only")
}
