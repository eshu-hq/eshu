// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"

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
	_, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.VulnerabilityCVEFactKind},
	}, nil, writeRes, 42, fanout.InFlightAtLoadEnd{})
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
	if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
	}, nil, writeRes, 7, fanout.InFlightAtLoadEnd{}); err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if len(fanOut.findCalls) != 0 || len(fanOut.reopened) != 0 {
		t.Fatalf("holder reads/reopens = %d/%v, want 0/none under active cutover", len(fanOut.findCalls), fanOut.reopened)
	}
	if port.invalidateCalls != 1 {
		t.Fatalf("InvalidateImpactedAssets calls = %d, want 1 for the operator-suppression pass", port.invalidateCalls)
	}
}

// TestPostWriteCutoverBypassNonSuppressionFixtureScopeSkipsInvalidation is the
// regression test for the #12921 impact-family self-invalidation loop: a
// non-operator, non-asset vulnerability_intelligence:* scope carrying only CVE
// and OS-advisory facts (zero suppression facts, zero SuppressionCVEIDs) must
// never invoke operator suppression invalidation, whereas a pass that actually
// carries a vulnerability.suppression envelope or SuppressionCVEIDs still does.
func TestPostWriteCutoverBypassNonSuppressionFixtureScopeSkipsInvalidation(t *testing.T) {
	t.Parallel()

	cveEnv := facts.Envelope{
		FactID:   "f-cve-1",
		ScopeID:  "vulnerability_intelligence:supply-chain-demo:debian-image",
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload:  map[string]any{"cve_id": "CVE-2026-00010"},
	}
	supEnv := facts.Envelope{
		FactID:   "f-sup-1",
		ScopeID:  "custom:suppression-scope",
		FactKind: chain.VulnerabilitySuppressionFactKind,
		Payload:  map[string]any{"scope": map[string]any{"cve_id": "CVE-2026-00010"}},
	}

	t.Run("non-suppression vulnerability_intelligence scope skips invalidation", func(t *testing.T) {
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
		intent := reducercontract.Intent{
			IntentID:     "i-demo-debian",
			ScopeID:      "vulnerability_intelligence:supply-chain-demo:debian-image",
			GenerationID: "cassette-vulnintel-scd-gen2",
			Domain:       reducercontract.DomainSupplyChainImpact,
		}
		if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
			ScopeFactKinds: []string{chain.VulnerabilityCVEFactKind},
		}, []facts.Envelope{cveEnv}, SupplyChainImpactWriteResult{
			ChangedCVEIDs:    []string{"CVE-2026-00010"},
			EvidenceComplete: true,
		}, 9, fanout.InFlightAtLoadEnd{}); err != nil {
			t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
		}
		if port.invalidateCalls != 0 {
			t.Fatalf("InvalidateImpactedAssets calls = %d, want 0 for non-suppression vulnerability_intelligence scope", port.invalidateCalls)
		}
	})

	t.Run("non-operator scope carrying suppression envelope still invalidates", func(t *testing.T) {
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
		intent := reducercontract.Intent{
			IntentID:     "i-custom-sup",
			ScopeID:      "custom:suppression-scope",
			GenerationID: "gen-sup-1",
			Domain:       reducercontract.DomainSupplyChainImpact,
		}
		if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
			ScopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
		}, []facts.Envelope{supEnv}, SupplyChainImpactWriteResult{
			EvidenceComplete: true,
		}, 10, fanout.InFlightAtLoadEnd{}); err != nil {
			t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
		}
		if port.invalidateCalls != 1 {
			t.Fatalf("InvalidateImpactedAssets calls = %d, want 1 for pass carrying suppression envelope", port.invalidateCalls)
		}
	})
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
	}, evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.VulnerabilitySuppressionFactKind},
	}, nil, SupplyChainImpactWriteResult{
		SuppressionCVEIDs: []string{"CVE-2026-2002"},
		ChangedCVEIDs:     []string{"CVE-2026-2002"},
		EvidenceComplete:  true,
	}, 7, fanout.InFlightAtLoadEnd{})
	if err == nil {
		t.Fatal("postWriteFanOutAndInvalidate() under cutover bypass swallowed the suppression-invalidation error, want error")
	}
}

// TestPostWriteCutoverBypassEarlyReturnArms isolates every early-return arm
// of postWriteCutoverBypass: each of stamped, owed, changed CVEs, touched
// groups, fanout_remaining, and fanout_sbom_remaining alone forces the state
// update, and only the all-empty pass returns without touching fan-out state.
// The continuation arms pin the P2-blocking #1 fix: pre-existing
// fanout_remaining / fanout_sbom_remaining debt always drains instead of
// re-pending on every claim.
func TestPostWriteCutoverBypassEarlyReturnArms(t *testing.T) {
	t.Parallel()

	stamp := map[string]any{"scope_id": "git-repository-scope:repository:svc", "generation_id": "g1", "cves": []any{"CVE-2026-9999"}}
	for _, tc := range []struct {
		name       string
		payload    map[string]any
		write      SupplyChainImpactWriteResult
		wantStates int
	}{
		{"no-op", nil, SupplyChainImpactWriteResult{}, 0},
		{"stamped-only", map[string]any{PayloadKeyFanOutOrigin: stamp}, SupplyChainImpactWriteResult{}, 1},
		{"owed-only", map[string]any{PayloadKeyFanOutOwed: true}, SupplyChainImpactWriteResult{}, 1},
		{"changed-only", nil, SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-1001"}}, 1},
		{"touched-only", nil, SupplyChainImpactWriteResult{TouchedGroupIDs: []string{"G-1"}}, 1},
		{"remaining-only", map[string]any{PayloadKeyFanOutRemaining: []any{"other-scope"}}, SupplyChainImpactWriteResult{}, 1},
		{"sbom-remaining-only", map[string]any{PayloadKeyFanOutSBOMRemaining: []any{"other-scope"}}, SupplyChainImpactWriteResult{}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
			fanOut := &stubFanOut{clearResult: true, payload: tc.payload}
			h := SupplyChainImpactHandler{
				FanOut:                      fanOut,
				CatalogAssetIndex:           port,
				AssetIndexBackfillEnabled:   true,
				AssetOwnedEvaluationEnabled: true,
				VulnIntelCutoverEnabled:     true,
			}
			intent := reducercontract.Intent{
				IntentID:     "i-arm",
				ScopeID:      "git-repository-scope:repository:svc",
				GenerationID: "gen-svc-2",
				Domain:       reducercontract.DomainSupplyChainImpact,
				Payload:      tc.payload,
			}
			if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{}, nil, tc.write, 42, fanout.InFlightAtLoadEnd{}); err != nil {
				t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
			}
			if len(fanOut.stateCalls) != tc.wantStates {
				t.Fatalf("UpdateFanOutState calls = %d, want %d", len(fanOut.stateCalls), tc.wantStates)
			}
			if tc.wantStates == 0 {
				return
			}
			state := fanOut.stateCalls[0]
			if !state.ReplaceRemaining || len(state.Remaining) != 0 || len(state.SBOMRemaining) != 0 {
				t.Fatalf("UpdateFanOutState = %+v, want ReplaceRemaining with drained continuation debt", state)
			}
		})
	}
}

// TestPostWriteCutoverBypassClearOwedMirrorsWriterSet pins the clear
// condition arm by arm: an owed rerun or a commit that changed rows or
// touched a group owes the marker, and an unchanged unowed pass does not.
func TestPostWriteCutoverBypassClearOwedMirrorsWriterSet(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		payload   map[string]any
		write     SupplyChainImpactWriteResult
		wantClear bool
	}{
		{"owed rerun clears", map[string]any{PayloadKeyFanOutOwed: true}, SupplyChainImpactWriteResult{}, true},
		{"changed commit clears", nil, SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-1001"}}, true},
		{"touched commit clears", nil, SupplyChainImpactWriteResult{TouchedGroupIDs: []string{"G-1"}}, true},
		{"stamped unchanged pass keeps", map[string]any{PayloadKeyFanOutOrigin: map[string]any{"scope_id": "s", "generation_id": "g"}}, SupplyChainImpactWriteResult{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
			fanOut := &stubFanOut{clearResult: true, payload: tc.payload}
			h := SupplyChainImpactHandler{
				FanOut:                      fanOut,
				CatalogAssetIndex:           port,
				AssetIndexBackfillEnabled:   true,
				AssetOwnedEvaluationEnabled: true,
				VulnIntelCutoverEnabled:     true,
			}
			intent := reducercontract.Intent{
				IntentID:     "i-owed",
				ScopeID:      "git-repository-scope:repository:svc",
				GenerationID: "gen-svc-2",
				Domain:       reducercontract.DomainSupplyChainImpact,
				Payload:      tc.payload,
			}
			if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{}, nil, tc.write, 42, fanout.InFlightAtLoadEnd{}); err != nil {
				t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
			}
			if len(fanOut.stateCalls) != 1 {
				t.Fatalf("UpdateFanOutState calls = %d, want 1", len(fanOut.stateCalls))
			}
			if fanOut.stateCalls[0].ClearOwed != tc.wantClear {
				t.Fatalf("ClearOwed = %v, want %v", fanOut.stateCalls[0].ClearOwed, tc.wantClear)
			}
		})
	}
}

// TestIsSBOMScopeIDPinsAllSBOMPrefixes covers every SBOM scope shape (plus
// surrounding whitespace) and the near-miss non-SBOM scopes, so the cutover
// SBOM arm neither bypasses an SBOM pass nor fan-outs a non-SBOM one.
func TestIsSBOMScopeIDPinsAllSBOMPrefixes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		scope string
		want  bool
	}{
		{"sbom://acme/web", true},
		{"sbom_attestation:doc-1", true},
		{"sbom-attestation:doc-1", true},
		{"  sbom://acme/web  ", true},
		{"sbom", false},
		{"sbom:", false},
		{"oci_registry:ghcr.io/acme/web", false},
		{"git-repository-scope:repository:svc", false},
		{"vuln-intel://nvd/cve", false},
		{"operator:vulnerability_suppressions", false},
		{"", false},
	} {
		if got := fanout.IsSBOMScopeID(tc.scope); got != tc.want {
			t.Errorf("isSBOMScopeID(%q) = %v, want %v", tc.scope, got, tc.want)
		}
	}
}

// TestPostWriteSBOMCutoverPropagatesHolderReadError proves the SBOM legacy
// arm keeps the fail-closed contract: a holder-read failure fails the pass
// instead of acknowledging it.
func TestPostWriteSBOMCutoverPropagatesHolderReadError(t *testing.T) {
	t.Parallel()

	port := &fakeCatalogAssetIndexPort{assetEvalReady: true, cutoverReady: true}
	fanOut := &stubFanOut{findErr: errors.New("holder read unavailable")}
	h := SupplyChainImpactHandler{
		FanOut:                      fanOut,
		CatalogAssetIndex:           port,
		AssetIndexBackfillEnabled:   true,
		AssetOwnedEvaluationEnabled: true,
		VulnIntelCutoverEnabled:     true,
	}
	intent := reducercontract.Intent{
		IntentID:     "i-sbom-err",
		ScopeID:      "sbom://acme/web",
		GenerationID: "gen-sbom-2",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Payload:      map[string]any{PayloadKeyFanOutOwed: true},
	}
	writeRes := SupplyChainImpactWriteResult{
		ChangedCVEIDs:    []string{"CVE-2026-1001"},
		EvidenceComplete: true,
	}
	if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{}, nil, writeRes, 42, fanout.InFlightAtLoadEnd{}); err == nil {
		t.Fatal("postWriteFanOutAndInvalidate() on an sbom:// pass swallowed the holder-read error, want error")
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
	if _, err := h.postWriteFanOutAndInvalidate(context.Background(), intent, evidence.SupplyChainImpactLoadedEvidence{
		ScopeFactKinds: []string{chain.VulnerabilityCVEFactKind},
	}, nil, writeRes, 42, fanout.InFlightAtLoadEnd{}); err != nil {
		t.Fatalf("postWriteFanOutAndInvalidate() error = %v", err)
	}
	if len(fanOut.findCalls) == 0 {
		t.Fatal("FindHolderScopes was not called with cutover not ready, want legacy fan-out preserved")
	}
	if len(fanOut.reopened) != 1 || fanOut.reopened[0] != "git-repository-scope:repository:other" {
		t.Fatalf("reopened = %v, want the cross-asset holder reopened on the legacy path", fanOut.reopened)
	}
}
