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

// TestLoadSupplyChainImpactEvidenceSSMHostTruncationMarksBudgetPartial proves
// a cut cross-scope SSM host read marks the pass partial: the reader reports
// truncated precisely when its limit cut the set, and the stage must
// propagate that into truncation.budget so the writer upserts without
// retracting. A silently complete pass would retract findings it merely did
// not reach.
func TestLoadSupplyChainImpactEvidenceSSMHostTruncationMarksBudgetPartial(t *testing.T) {
	t.Parallel()

	const (
		intentScopeID      = "sbom://ami-baked-truncated"
		intentGenerationID = "generation-ami-truncated"
		instanceID         = "i-0abcdef1234567890"
	)
	loader := &scanScopedSupplyChainImpactFactLoader{
		factsByScope: map[string][]facts.Envelope{
			scanScopedFactLoaderKey(intentScopeID, intentGenerationID): {
				ssmHostDocumentFact("doc-scope-trunc", "doc-ami-trunc", "host", instanceID),
				ssmHostAttachmentFact("attachment-scope-trunc", "doc-ami-trunc", "host", instanceID),
			},
		},
		ssmHostFactEnvelopes: []facts.Envelope{
			testutil.SSMHostPlatformImpactFact("platform-crossscope-trunc", instanceID),
		},
		ssmHostTruncated: true,
	}
	port := &fakeCatalogAssetIndexPort{assetEvalReady: true}
	handler := SupplyChainImpactHandler{
		FactLoader:                  loader,
		CatalogAssetIndex:           port,
		AssetOwnedEvaluationEnabled: true,
	}

	loaded, _, err := handler.loadSupplyChainImpactEvidence(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-truncated",
		ScopeID:      intentScopeID,
		GenerationID: intentGenerationID,
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSupplyChainImpact,
	})
	if err != nil {
		t.Fatalf("loadSupplyChainImpactEvidence() error = %v, want nil", err)
	}
	if !loaded.Truncation.Budget {
		t.Fatal("truncation.budget = false after a truncated SSM host read: the pass would retract findings it did not reach")
	}
	if !loaded.Truncation.Partial() {
		t.Fatal("truncation.partial() = false after a truncated SSM host read: the writer would retract")
	}
}
