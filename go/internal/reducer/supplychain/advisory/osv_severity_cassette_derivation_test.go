// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core/cvss"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestGoldenCassetteEveryOSVCVEFactDerivesSeverity requires every OSV
// vulnerability.cve fact in the golden vulnerability fixture scopes to give
// the reducer a usable severity. TestGoldenCassetteOSVSeverityReachesImpactFinding
// replays only the CVE-2026-9229 scope end to end, and the collector's
// producer guard proves the vector and label are producer-exact but not that
// the reducer can score them. A prefix-valid but unsupported vector on another
// OSV fact, such as CVSS:3.1/NOT-A-VECTOR, would pass both and leave that
// finding with no derived score, only the bucket its label sets. This guard
// decodes each fact through the reducer's typed seam and runs the same
// DeriveSeverity call the finding builder runs, so the failure names the
// advisory.
func TestGoldenCassetteEveryOSVCVEFactDerivesSeverity(t *testing.T) {
	t.Parallel()

	checked := 0
	for _, scopeID := range testutil.GoldenCassetteScopeIDs() {
		for _, envelope := range testutil.LoadGoldenCassetteScopeEnvelopes(t, scopeID) {
			if envelope.FactKind != chain.VulnerabilityCVEFactKind || envelope.Payload["source"] != "osv" {
				continue
			}
			checked++
			cve, err := advisory.SupplyChainCVEFromEnvelope(envelope)
			if err != nil {
				t.Errorf("%s %s: decode vulnerability.cve: %v", scopeID, envelope.StableFactKey, err)
				continue
			}
			severity := cvss.DeriveSeverity(cve.CVSSScore, cve.CVSSVector, cve.SeverityLabel)
			if severity.Score <= 0 || severity.ScoreSource != cvss.ScoreSourceDerivedFromVector || severity.Bucket == cvss.BucketNone {
				t.Errorf("%s: advisory %s (%s) carries vector %q and label %q but the reducer derives %+v; OSV severity must be usable by cvss.DeriveSeverity",
					scopeID, cve.AdvisoryID, cve.CVEID, cve.CVSSVector, cve.SeverityLabel, severity)
			}
		}
	}
	if checked < 3 {
		t.Fatalf("checked %d OSV vulnerability.cve facts across fixture scopes, want at least 3; the guard would be vacuous", checked)
	}
}
