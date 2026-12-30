// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestLoadSupplyChainImpactEvidenceAuthorizedStaticAssetOwnedRunsPostLoadAdvisories
// is the regression guard for the authorized-static asset-owned post-load
// stage: a protection-engaged asset-owned pass must still run
// finalizeAssetOwnedPostLoadEvidence, which re-matches the cloned public
// advisories against the fully loaded envelope set. The active-evidence round
// below introduces the only seed the static advisory matches, so the pre-load
// append cannot see it yet: without the post-load run the advisory is dropped
// while the pass still reports Complete.
func TestLoadSupplyChainImpactEvidenceAuthorizedStaticAssetOwnedRunsPostLoadAdvisories(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "git-repository-scope:repository:r-auth-postload"
		generationID = "generation-auth-postload"
	)
	loader := &scanScopedSupplyChainImpactFactLoader{
		factsByScope: map[string][]facts.Envelope{
			scanScopedFactLoaderKey(scopeID, generationID): {
				testutil.VulnerabilityAffectedPackageFact("scope-lodash", "CVE-2026-1001", "pkg:npm/lodash@4.17.21", "npm", "lodash", "<4.17.21", "4.17.21"),
			},
		},
		activeFacts: []facts.Envelope{
			testutil.VulnerabilityAffectedPackageFact("active-react", "CVE-2026-1002", "pkg:npm/react@18.0.0", "npm", "react", "<18.0.0", "18.0.3"),
		},
	}
	port := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	handler := SupplyChainImpactHandler{
		FactLoader:                  loader,
		CatalogAssetIndex:           port,
		AssetOwnedEvaluationEnabled: true,
		authorizedStaticOnly:        true,
		authorizedStaticAdvisories: []facts.Envelope{
			testutil.VulnerabilityAffectedPackageFact("static-adv-react", "CVE-2026-1002", "pkg:npm/react@18.0.0", "npm", "react", "<18.0.0", "18.0.3"),
		},
	}

	loaded, _, err := handler.loadSupplyChainImpactEvidence(context.Background(), reducercontract.Intent{
		IntentID:     "intent-auth-postload",
		ScopeID:      scopeID,
		GenerationID: generationID,
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
	})
	if err != nil {
		t.Fatalf("loadSupplyChainImpactEvidence() error = %v, want nil", err)
	}
	for _, envelope := range loaded.Envelopes {
		if envelope.FactID == "static-adv-react" {
			return
		}
	}
	t.Fatal("post-load authorized advisory static-adv-react missing: authorizedStaticOnly asset-owned pass dropped finalizeAssetOwnedPostLoadEvidence")
}
