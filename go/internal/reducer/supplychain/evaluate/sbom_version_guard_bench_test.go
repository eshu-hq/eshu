// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// BenchmarkSBOMVersionGuard measures one package advisory and attached image
// through the reducer's in-memory classification path.
func BenchmarkSBOMVersionGuard(b *testing.B) {
	affected := testutil.VulnerabilityAffectedPackageMalformedRangeFact(
		"affected-bench", "CVE-2026-91913", testutil.CrossScopeAffectedPackageID,
		"npm", "lodash", "4.17.11", "4.17.21",
	)
	affected.Payload["purl"] = testutil.CrossScopeAffectedPURL
	component := testutil.SBOMComponentImpactFactWithPackageID(
		"component-bench", "doc-bench", "pkg:npm/lodash@4.17.12", testutil.CrossScopeAffectedPackageID,
	)
	component.Payload["version"] = "4.17.12"
	envelopes := []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-bench", "CVE-2026-91913", 8.0),
		affected,
		component,
		testutil.SBOMAttachmentImpactFact("attachment-bench", "doc-bench", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("image-bench", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	}
	b.ReportAllocs()
	for range b.N {
		findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
		if len(findings) != 1 {
			b.Fatalf("findings=%d, want 1", len(findings))
		}
	}
}
