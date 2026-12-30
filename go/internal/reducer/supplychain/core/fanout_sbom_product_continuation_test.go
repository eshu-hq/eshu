// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestSBOMProductFanOutContinuationPreservesSentinelStamp pins #11743 P1-1:
// when more than fanOutHolderCap (256) SBOM scopes match an NVD affected_product
// change, claim 1 reopens the first 256 with ["*"] and persists the overflow,
// and claim 2 (the continuation drain) MUST still prefilter the overflow
// against ["*"] and reopen every remaining SBOM scope with ["*"] rather than
// downgrading to a bounded CVE stamp.
func TestSBOMProductFanOutContinuationPreservesSentinelStamp(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		cveID           = "CVE-2026-9750"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
		totalSBOMs      = 270
	)

	cveEnv := testutil.VulnerabilityCVEFact("cve-9750", cveID, 8.2)
	cveEnv.ScopeID = nvdScope
	prodEnv := testutil.VulnerabilityAffectedProductWithRangeFact(
		"prod-9750", cveID, opensslWildcard, "mc-9750", true,
		"3.0.0", "", "", "3.0.12",
	)
	prodEnv.ScopeID = nvdScope

	candidates := make([]SBOMProductHolderCandidate, 0, totalSBOMs)
	queuedScoped := make(map[string]bool)
	for i := 0; i < totalSBOMs; i++ {
		scopeID := fmt.Sprintf("sbom://image/app-%03d", i)
		candidates = append(candidates, SBOMProductHolderCandidate{
			ScopeID: scopeID,
			CPE:     opensslInRange,
			Version: "3.0.11",
		})
		// Mark the last 5 overflow holders as already queued for a bounded
		// scoped pass on another CVE: claim 2's prefilter MUST check them
		// against ["*"], NOT drop them under a bounded stamp.
		if i >= totalSBOMs-5 {
			queuedScoped[scopeID] = true
		}
	}

	port := &sbomProductFanOutStub{
		stubFanOut:     &stubFanOut{payload: map[string]any{}},
		sbomCandidates: candidates,
		queuedScoped:   queuedScoped,
	}
	h := SupplyChainImpactHandler{
		FactLoader: &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
		Writer: &changeWriter{result: SupplyChainImpactWriteResult{
			ChangedCVEIDs:         []string{cveID},
			IdentityReported:      true,
			IdentityChangedCVEIDs: []string{cveID},
		}},
		FencingTokenIssuer:     &countingIssuer{},
		FanOut:                 port,
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}

	// Claim 1: reopens first 256 with ["*"] and persists the remaining 14.
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-nvd-cont",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      nvdScope,
		GenerationID: "gen-nvd-1",
		AttemptCount: 1,
		Payload:      port.payload,
	}); err != nil {
		t.Fatalf("claim 1 Handle() error = %v", err)
	}
	if len(port.reopened) != fanout.FanOutHolderCap {
		t.Fatalf("claim 1 reopened = %d, want %d", len(port.reopened), fanout.FanOutHolderCap)
	}
	for i, origin := range port.origins {
		if !slices.Equal(origin.CVEIDs, []string{FanOutStampSentinel}) {
			t.Fatalf("claim 1 origin[%d] = %v, want [%s]", i, origin.CVEIDs, FanOutStampSentinel)
		}
	}
	remainingAfter1 := finding.FanOutRemaining(reducercontract.Intent{Payload: port.payload})
	if len(remainingAfter1) != totalSBOMs-fanout.FanOutHolderCap {
		t.Fatalf("claim 1 remaining = %d, want %d", len(remainingAfter1), totalSBOMs-fanout.FanOutHolderCap)
	}

	// Claim 2: continuation drain with the persisted payload. Writer returns
	// empty ChangedCVEIDs (same generation already committed on claim 1).
	h.Writer = &changeWriter{result: SupplyChainImpactWriteResult{IdentityReported: true}}
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-nvd-cont",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      nvdScope,
		GenerationID: "gen-nvd-1",
		AttemptCount: 1,
		Payload:      port.payload,
	}); err != nil {
		t.Fatalf("claim 2 Handle() error = %v", err)
	}
	if len(port.reopened) != totalSBOMs {
		t.Fatalf("total reopened after claim 2 = %d, want %d (queued-scoped overflow must not be prefiltered out)", len(port.reopened), totalSBOMs)
	}
	for i := fanout.FanOutHolderCap; i < len(port.origins); i++ {
		if !slices.Equal(port.origins[i].CVEIDs, []string{FanOutStampSentinel}) {
			t.Fatalf("claim 2 overflow holder %q origin = %v, want [%s]", port.reopened[i], port.origins[i].CVEIDs, FanOutStampSentinel)
		}
	}
	if _, still := port.payload[PayloadKeyFanOutRemaining]; still {
		t.Fatalf("fanout_remaining survived final drain: %v", port.payload[PayloadKeyFanOutRemaining])
	}
	if _, still := port.payload[PayloadKeyFanOutSBOMRemaining]; still {
		t.Fatalf("fanout_sbom_remaining survived final drain: %v", port.payload[PayloadKeyFanOutSBOMRemaining])
	}
}

// TestSBOMProductFanOutContinuationMixedFindingAndSBOMHolders verifies that a
// continuation spanning both finding-only holders (bounded stamp) and SBOM
// product holders (sentinel ["*"]) keeps each holder's exact stamp semantics
// across claim boundaries.
func TestSBOMProductFanOutContinuationMixedFindingAndSBOMHolders(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		cveID           = "CVE-2026-9754"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)
	cveEnv := testutil.VulnerabilityCVEFact("cve-9754", cveID, 8.2)
	cveEnv.ScopeID = nvdScope
	prodEnv := testutil.VulnerabilityAffectedProductWithRangeFact("prod-9754", cveID, opensslWildcard, "mc-9754", true, "3.0.0", "", "", "3.0.12")
	prodEnv.ScopeID = nvdScope

	// 255 finding-only holders ("a-finding-...") + 5 SBOM holders ("z-sbom-...") +
	// 5 finding-only holders ("z-zfinding-...") so both kinds spill into claim 2.
	findingHolders := make([]string, 0, 260)
	for i := 0; i < 255; i++ {
		findingHolders = append(findingHolders, fmt.Sprintf("a-finding-%03d", i))
	}
	for i := 0; i < 5; i++ {
		findingHolders = append(findingHolders, fmt.Sprintf("z-zfinding-%03d", i))
	}
	sbomCandidates := make([]SBOMProductHolderCandidate, 0, 5)
	for i := 0; i < 5; i++ {
		sbomCandidates = append(sbomCandidates, SBOMProductHolderCandidate{
			ScopeID: fmt.Sprintf("z-sbom-%03d", i),
			CPE:     opensslInRange,
			Version: "3.0.11",
		})
	}
	// Mark both a spilled SBOM holder and a spilled finding-only holder as queued
	// for a bounded scoped pass covering cveID: on claim 2, the finding-only
	// holder is prefiltered out, while the SBOM holder MUST NOT be dropped and
	// MUST reopen with ["*"].
	port := &sbomProductFanOutStub{
		stubFanOut: &stubFanOut{
			holders: findingHolders,
			payload: map[string]any{
				PayloadKeyFanOutOrigin: map[string]any{
					"scope_id": "scope:other", "generation_id": "g0", "intent_id": "i0",
					"cves": []any{cveID},
				},
			},
		},
		sbomCandidates: sbomCandidates,
		queuedScoped: map[string]bool{
			"z-sbom-004":     true,
			"z-zfinding-004": true,
		},
	}
	h := SupplyChainImpactHandler{
		FactLoader: &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
		Writer: &changeWriter{result: SupplyChainImpactWriteResult{
			ChangedCVEIDs:         []string{cveID},
			IdentityReported:      true,
			IdentityChangedCVEIDs: []string{cveID},
		}},
		FencingTokenIssuer: &countingIssuer{},
		FanOut:             port,
	}
	// Claim 1: genuine (AttemptCount=2 bypasses oneHop even with stamp present).
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-mixed", Domain: reducercontract.DomainSupplyChainImpact,
		ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 2, Payload: port.payload,
	}); err != nil {
		t.Fatalf("claim 1 error = %v", err)
	}
	if len(port.reopened) != fanout.FanOutHolderCap {
		t.Fatalf("claim 1 reopened = %d, want %d", len(port.reopened), fanout.FanOutHolderCap)
	}
	// Claim 2: simulate another pass stamping a bounded origin onto the item
	// before the continuation drain claims it (so stampOut = [cveID]), and mark
	// one spilled SBOM holder + one spilled finding holder as queued for a
	// bounded scoped pass. On claim 2, the finding-only holder is prefiltered
	// out while the SBOM holder MUST NOT be dropped and MUST reopen with ["*"].
	port.payload[PayloadKeyFanOutOrigin] = map[string]any{
		"scope_id": "scope:other", "generation_id": "g0", "intent_id": "i1",
		"cves": []any{cveID},
	}
	port.queuedScoped = map[string]bool{
		"z-sbom-004":     true,
		"z-zfinding-003": true,
	}
	h.Writer = &changeWriter{result: SupplyChainImpactWriteResult{IdentityReported: true}}
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-mixed", Domain: reducercontract.DomainSupplyChainImpact,
		ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 2, Payload: port.payload,
	}); err != nil {
		t.Fatalf("claim 2 error = %v", err)
	}
	originByScope := make(map[string][]string, len(port.reopened))
	for i, scope := range port.reopened {
		originByScope[scope] = port.origins[i].CVEIDs
	}
	for i := 0; i < 5; i++ {
		s := fmt.Sprintf("z-sbom-%03d", i)
		if !slices.Equal(originByScope[s], []string{FanOutStampSentinel}) {
			t.Fatalf("SBOM holder %q origin = %v, want [%s]", s, originByScope[s], FanOutStampSentinel)
		}
	}
	for i := 0; i < 3; i++ {
		f := fmt.Sprintf("z-zfinding-%03d", i)
		if !slices.Equal(originByScope[f], []string{cveID}) {
			t.Fatalf("finding-only holder %q origin = %v, want [%s]", f, originByScope[f], cveID)
		}
	}
	if _, reopened := originByScope["z-zfinding-003"]; reopened {
		t.Fatalf("queued-scoped finding-only holder z-zfinding-003 should have been prefiltered on claim 2")
	}
}
