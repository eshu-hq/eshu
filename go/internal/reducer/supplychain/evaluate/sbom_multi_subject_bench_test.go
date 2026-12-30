// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// BenchmarkSBOMMultiSubjectFanout measures one advisory across one, two, and
// sixteen independently attached image subjects.
func BenchmarkSBOMMultiSubjectFanout(b *testing.B) {
	for _, count := range []int{1, 2, 16} {
		b.Run(fmt.Sprintf("subjects_%d", count), func(b *testing.B) {
			envelopes := []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-bench", "CVE-2026-91913", 8.0),
				testutil.VulnerabilityAffectedPackageMalformedRangeFact("affected-bench", "CVE-2026-91913", testutil.CrossScopeAffectedPackageID, "npm", "lodash", "4.17.11", "4.17.21"),
			}
			for i := range count {
				id := fmt.Sprintf("bench-%d", i)
				digest := fmt.Sprintf("sha256:%064x", i+1)
				envelopes = append(envelopes,
					testutil.SBOMComponentImpactFactWithPackageIDVersion("component-"+id, "doc-"+id, "pkg:npm/lodash@4.17.12", testutil.CrossScopeAffectedPackageID, "4.17.12"),
					testutil.SBOMAttachmentImpactFact("attachment-"+id, "doc-"+id, digest),
					testutil.ContainerImageIdentityImpactFact("image-"+id, digest, testutil.RepositoryID),
				)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)
				if len(findings) != count {
					b.Fatalf("findings=%d, want %d", len(findings), count)
				}
			}
		})
	}
}
