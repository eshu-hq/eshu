// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestVulnIntelCutoverReturnsBoundedEmptyCrossScopeInterest13175 pins #13175:
// a Stage 2B cutover result on a vuln-intel:// scope must carry a non-nil
// bounded empty CrossScopeInterest so the Ack persists
// cross_scope_interest_unbounded=FALSE / cross_scope_producer_relevant=FALSE
// (#11920) instead of taking the legacy Ack path whose migration 382 trigger
// flips unbounded=TRUE and lets every cross-scope completion event reopen it.
func TestVulnIntelCutoverReturnsBoundedEmptyCrossScopeInterest13175(t *testing.T) {
	t.Parallel()

	fanOut := &stubFanOut{holders: []string{"git-repository-scope:repository:r1"}}
	writer := &changeWriter{result: SupplyChainImpactWriteResult{FactsRetracted: 1}}
	idxPort := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	h := fanOutHandler(fanOut, writer, nil)
	h.CatalogAssetIndex = idxPort
	h.AssetIndexBackfillEnabled = true
	h.AssetOwnedEvaluationEnabled = true
	h.VulnIntelCutoverEnabled = true

	res, err := h.Handle(context.Background(), fanOutIntent(1, nil))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.SubSignals["eval_mode_vuln_intel_cutover"] != 1 {
		t.Fatalf("expected vuln-intel cutover pass, subsignals = %+v", res.SubSignals)
	}
	interest := res.CrossScopeInterest
	if interest == nil {
		t.Fatal("cutover result CrossScopeInterest = nil, want bounded empty Replace interest (#13175)")
	}
	if interest.Mode != reducercontract.CrossScopeInterestModeReplace {
		t.Errorf("CrossScopeInterest.Mode = %q, want %q", interest.Mode, reducercontract.CrossScopeInterestModeReplace)
	}
	if interest.Unbounded {
		t.Errorf("CrossScopeInterest.Unbounded = true, want false")
	}
	if interest.ProducerRelevant {
		t.Errorf("CrossScopeInterest.ProducerRelevant = true, want false")
	}
	if len(interest.Digests) != 0 || len(interest.ImageRefs) != 0 || len(interest.RepositoryIDs) != 0 {
		t.Errorf("CrossScopeInterest keys = digests=%v image_refs=%v repository_ids=%v, want all empty",
			interest.Digests, interest.ImageRefs, interest.RepositoryIDs)
	}
}
