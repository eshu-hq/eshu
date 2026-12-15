// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestPostWriteCutoverBypassSkipsHolderReads is the red-first proof for
// #11943 Stage 2B-3 PR1: under active cutover (VulnIntelCutoverEnabled plus a
// ready catalog/asset index) an asset-owned pass must execute zero
// FindHolderScopes-family reads while still updating fan-out state, clearing
// the replay flag, and invalidating operator-suppression assets.
func TestPostWriteCutoverBypassSkipsHolderReads(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{
		holders:     []string{"vuln-intel://nvd/cve", "git-repository-scope:repository:other"},
		clearResult: true,
		payload: map[string]any{
			PayloadKeyFanOutOwed:   true,
			PayloadKeyFanOutOrigin: map[string]any{"scope_id": "git-repository-scope:repository:svc", "generation_id": "g1", "cves": []any{"CVE-2026-9999"}},
		},
	}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-cutover-bypass",
		ScopeID:      "git-repository-scope:repository:svc",
		GenerationID: "gen-svc-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Payload:      fanOut.payload,
	}
	writeRes := SupplyChainImpactWriteResult{
		ChangedCVEIDs:     []string{"CVE-2026-1001"},
		DerivedCVEIDs:     []string{"CVE-2026-1001"},
		SuppressionCVEIDs: []string{"CVE-2026-1001"},
		EvidenceComplete:  true,
	}
	_, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, supplyChainImpactLoadedEvidence{
		scopeFactKinds: []string{chain.VulnerabilityCVEFactKind},
	}, nil, writeRes, 42, inFlightAtLoadEnd{})
	if err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if len(fanOut.findCalls) != 0 {
		t.Fatalf("FindHolderScopes calls = %d, want 0 under active cutover", len(fanOut.findCalls))
	}
	if len(fanOut.massCalls) != 0 {
		t.Fatalf("EstimateHolderMasses calls = %d, want 0 under active cutover", len(fanOut.massCalls))
	}
	if len(fanOut.routingMassCalls) != 0 {
		t.Fatalf("EstimateHolderRoutingMasses calls = %d, want 0 under active cutover", len(fanOut.routingMassCalls))
	}
	if len(fanOut.reopened) != 0 {
		t.Fatalf("reopened holders = %v, want none under active cutover", fanOut.reopened)
	}
	if len(fanOut.stateCalls) != 1 {
		t.Fatalf("UpdateFanOutState calls = %d, want 1", len(fanOut.stateCalls))
	}
	if len(fanOut.clearCalls) != 1 {
		t.Fatalf("ClearReplayFlagIfStampSeen calls = %d, want 1", len(fanOut.clearCalls))
	}
	if port.invalidateCalls != 0 {
		t.Fatalf("InvalidateImpactedAssets calls = %d, want 0 for an asset-owned pass with no suppression CVEs reaching the operator path", port.invalidateCalls)
	}
	if _, stillOwed := fanOut.payload[PayloadKeyFanOutOwed]; stillOwed {
		t.Fatal("PayloadKeyFanOutOwed was not cleared under cutover bypass")
	}
}

// TestPostWriteCutoverBypassOperatorPassInvalidatesSuppressions proves the
// operator-suppression pass bypasses holder reads too, while still routing
// suppression invalidation through winners_cve_owner_idx.
func TestPostWriteCutoverBypassOperatorPassInvalidatesSuppressions(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{holders: []string{"git-repository-scope:repository:svc"}, clearResult: true}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-op-bypass",
		ScopeID:      "operator:vulnerability_suppressions",
		GenerationID: "gen-op-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
	}
	writeRes := SupplyChainImpactWriteResult{
		SuppressionCVEIDs: []string{"CVE-2026-2002"},
		ChangedCVEIDs:     []string{"CVE-2026-2002"},
		EvidenceComplete:  true,
	}
	if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, supplyChainImpactLoadedEvidence{
		scopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
	}, nil, writeRes, 7, inFlightAtLoadEnd{}); err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if len(fanOut.findCalls) != 0 || len(fanOut.reopened) != 0 {
		t.Fatalf("holder reads/reopens = %d/%v, want 0/none under active cutover", len(fanOut.findCalls), fanOut.reopened)
	}
	if port.invalidateCalls != 1 {
		t.Fatalf("InvalidateImpactedAssets calls = %d, want 1 for the operator-suppression pass", port.invalidateCalls)
	}
}

// TestPostWriteCutoverBypassPropagatesSuppressionInvalidationError proves the
// bypass keeps the fail-closed contract: a suppression-invalidation failure
// under active cutover fails the pass instead of acknowledging it.
func TestPostWriteCutoverBypassPropagatesSuppressionInvalidationError(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{clearResult: true}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	port.invalidateErr = errors.New("db unavailable")
	_, err := h.postWriteFanOutAndInvalidate(context.Background(), reducercontract.Intent{
		IntentID:     "i-op-err",
		ScopeID:      "operator:vulnerability_suppressions",
		GenerationID: "gen-op-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
	}, supplyChainImpactLoadedEvidence{
		scopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
	}, nil, SupplyChainImpactWriteResult{
		SuppressionCVEIDs: []string{"CVE-2026-2002"},
		ChangedCVEIDs:     []string{"CVE-2026-2002"},
		EvidenceComplete:  true,
	}, 7, inFlightAtLoadEnd{})
	if err == nil {
		t.Fatal("postWriteFanOutAndInvalidate() under cutover bypass swallowed the suppression-invalidation error, want error")
	}
}

// TestPostWriteLegacyPreservedWhenCutoverNotReady proves the bypass is gated:
// with cutover disabled the legacy holder fan-out still runs.
func TestPostWriteLegacyPreservedWhenCutoverNotReady(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: false}
	fanOut := &stubFanOut{
		holders:     []string{"git-repository-scope:repository:other"},
		clearResult: true,
	}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-legacy",
		ScopeID:      "git-repository-scope:repository:svc",
		GenerationID: "gen-svc-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
	}
	writeRes := SupplyChainImpactWriteResult{
		ChangedCVEIDs:    []string{"CVE-2026-1001"},
		DerivedCVEIDs:    []string{"CVE-2026-1001"},
		EvidenceComplete: true,
	}
	if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, supplyChainImpactLoadedEvidence{
		scopeFactKinds: []string{chain.VulnerabilityCVEFactKind},
	}, nil, writeRes, 42, inFlightAtLoadEnd{}); err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if len(fanOut.findCalls) == 0 {
		t.Fatal("FindHolderScopes was not called with cutover not ready, want legacy fan-out preserved")
	}
	if len(fanOut.reopened) != 1 || fanOut.reopened[0] != "git-repository-scope:repository:other" {
		t.Fatalf("reopened = %v, want the cross-asset holder reopened on the legacy path", fanOut.reopened)
	}
}
