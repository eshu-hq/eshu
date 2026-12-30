// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

type sbomProductFanOutStub struct {
	*stubFanOut
	sbomCandidates []SBOMProductHolderCandidate
	sbomErr        error
	sbomCalls      [][]string
	sbomOwn        []string
	// queuedScoped scopes are queued only for a bounded CVE set (not full),
	// so FindQueuedHolderScopes drops them for bounded stamps but keeps them
	// when stampOut is unbounded (["*"] or empty).
	queuedScoped map[string]bool
}

func (s *sbomProductFanOutStub) FindSBOMProductHolderCandidates(
	_ context.Context,
	ownScopeID string,
	productKeys []string,
) ([]SBOMProductHolderCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sbomOwn = append(s.sbomOwn, ownScopeID)
	s.sbomCalls = append(s.sbomCalls, append([]string(nil), productKeys...))
	if s.sbomErr != nil {
		return nil, s.sbomErr
	}
	return append([]SBOMProductHolderCandidate(nil), s.sbomCandidates...), nil
}

func (s *sbomProductFanOutStub) FindQueuedHolderScopes(ctx context.Context, holders, stampOut []string) ([]string, error) {
	base, err := s.stubFanOut.FindQueuedHolderScopes(ctx, holders, stampOut)
	if err != nil {
		return nil, err
	}
	if len(s.queuedScoped) == 0 || len(stampOut) == 0 || evidence.FanOutStampSentinelExported(stampOut) {
		return base, nil
	}
	out := append([]string(nil), base...)
	for _, h := range holders {
		if s.queuedScoped[h] && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	slices.Sort(out)
	return out, nil
}

// TestNVDToSBOMReverseArrivalConvergence proves #11743 Candidate 2b end to end:
// SBOM scopes converge first (app-a has openssl 3.0.11 in-range, app-b has
// openssl 3.2.0 out-of-range, app-c has curl 8.4.0 unrelated), then an NVD
// wildcard vulnerability.affected_product arrives with [3.0.0, 3.0.12). The
// NVD pass does NOT pull SBOM components into its active-evidence budget; it
// discovers SBOM candidates for a:openssl:openssl, filters out app-b and app-c,
// reopens ONLY app-a with an unbounded one-hop stamp (["*"]), and app-a's
// reopened pass produces the derived_product finding without an SBOM re-ingest
// and without fanning out again.
func TestNVDToSBOMReverseArrivalConvergence(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		sbomScopeMatch  = "sbom://image/app-a"
		sbomScopeOOR    = "sbom://image/app-b"
		sbomScopeOther  = "sbom://image/app-c"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
		opensslOOR      = "cpe:2.3:a:openssl:openssl:3.2.0:*:*:*:*:*:*:*"
		curlPinned      = "cpe:2.3:a:haxx:curl:8.4.0:*:*:*:*:*:*:*"
		cveID           = "CVE-2026-9743"
		digestA         = "sha256:app-a-digest"
		repoA           = "repo://example/app-a"
	)

	// Step 1: SBOM scopes converge BEFORE NVD CVE arrives.
	compA := testutil.SBOMComponentCPEWithVersionFact("comp-a", "doc-a", opensslInRange, "3.0.11-r1", "pkg:apk/alpine/openssl@3.0.11-r1")
	compA.ScopeID = sbomScopeMatch
	attA := testutil.SBOMAttachmentImpactFact("att-a", "doc-a", digestA)
	attA.ScopeID = sbomScopeMatch
	imgA := testutil.ContainerImageIdentityImpactFact("img-a", digestA, repoA)
	imgA.ScopeID = sbomScopeMatch

	sbomLoaderBefore := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{compA, attA, imgA},
		activeForFilter: func(SupplyChainImpactFactFilter) []facts.Envelope {
			return nil // NVD CVE has not arrived yet.
		},
	}
	sbomWriterBefore := &recordingSupplyChainImpactWriter{}
	sbomHandlerBefore := SupplyChainImpactHandler{
		FactLoader:             sbomLoaderBefore,
		Writer:                 sbomWriterBefore,
		FencingTokenIssuer:     &countingIssuer{},
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}
	if _, err := sbomHandlerBefore.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sbom-a-t1",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      sbomScopeMatch,
		GenerationID: "gen-sbom-a-1",
		AttemptCount: 1,
	}); err != nil {
		t.Fatalf("SBOM pass before NVD arrival error = %v", err)
	}
	if sbomWriterBefore.calls != 1 || len(sbomWriterBefore.write.Findings) != 0 {
		t.Fatalf("expected 0 findings before NVD arrival, got calls=%d findings=%+v", sbomWriterBefore.calls, sbomWriterBefore.write.Findings)
	}

	// Step 2: NVD wildcard CVE arrives AFTER SBOM converged.
	cveEnv := testutil.VulnerabilityCVEFact("cve-9743", cveID, 8.6)
	cveEnv.ScopeID = nvdScope
	prodEnv := testutil.VulnerabilityAffectedProductWithRangeFact(
		"prod-9743", cveID, opensslWildcard, "mc-9743", true,
		"3.0.0", "", "", "3.0.12",
	)
	prodEnv.ScopeID = nvdScope

	nvdLoader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{cveEnv, prodEnv},
		activeForFilter: func(SupplyChainImpactFactFilter) []facts.Envelope {
			// Exact BranchSBOMComponentCPE returns nothing for wildcard criteria.
			return nil
		},
	}
	nvdBeginner, nvdTxState := wireBeginner()
	nvdTxState.candidates = []writer.SuppressionGeneration{wireGen("gen-nvd-2", 2, false, false)}
	nvdTxState.affectedProductWholeGen = [][2]string{{cveID, ""}}
	nvdWriter := PostgresSupplyChainImpactWriter{DB: nvdBeginner}
	port := &sbomProductFanOutStub{
		stubFanOut: &stubFanOut{},
		sbomCandidates: []SBOMProductHolderCandidate{
			{ScopeID: sbomScopeMatch, CPE: opensslInRange, Version: "3.0.11-r1", PURL: "pkg:apk/alpine/openssl@3.0.11-r1"},
			{ScopeID: sbomScopeOOR, CPE: opensslOOR, Version: "3.2.0-r0", PURL: "pkg:apk/alpine/openssl@3.2.0-r0"},
			{ScopeID: sbomScopeOther, CPE: curlPinned, Version: "8.4.0", PURL: "pkg:deb/debian/curl@8.4.0"},
		},
	}
	nvdHandler := SupplyChainImpactHandler{
		FactLoader:             nvdLoader,
		Writer:                 nvdWriter,
		FencingTokenIssuer:     &countingIssuer{},
		FanOut:                 port,
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}
	nvdRes, err := nvdHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-nvd-t2",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      nvdScope,
		GenerationID: "gen-nvd-2",
		AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("NVD pass Handle() error = %v", err)
	}
	if len(port.sbomCalls) != 1 || !slices.Equal(port.sbomCalls[0], []string{"a:openssl:openssl"}) {
		t.Fatalf("FindSBOMProductHolderCandidates calls = %v, want [[a:openssl:openssl]]", port.sbomCalls)
	}
	if !slices.Equal(port.reopened, []string{sbomScopeMatch}) {
		t.Fatalf("reopened = %v, want ONLY in-range [%s] (OOR %s and unrelated %s must not reopen)", port.reopened, sbomScopeMatch, sbomScopeOOR, sbomScopeOther)
	}
	if len(port.origins) != 1 || !slices.Equal(port.origins[0].CVEIDs, []string{FanOutStampSentinel}) {
		t.Fatalf("reopen origin = %+v, want unbounded sentinel stamp [%s]", port.origins, FanOutStampSentinel)
	}
	if got := nvdRes.SubSignals["fanout_sbom_product_keys"]; got != 1 {
		t.Fatalf("SubSignals[fanout_sbom_product_keys] = %v, want 1", got)
	}
	if got := nvdRes.SubSignals["fanout_sbom_product_holders"]; got != 1 {
		t.Fatalf("SubSignals[fanout_sbom_product_holders] = %v, want 1", got)
	}

	// Step 3: Reopened SBOM scope runs with the stamped origin -> produces the
	// derived_product finding without an SBOM re-ingest and does NOT fan out again.
	sbomLoaderAfter := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{compA, attA, imgA},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			var out []facts.Envelope
			if slices.Contains(filter.ProductCriteria, opensslWildcard) {
				out = append(out, prodEnv)
			}
			if slices.Contains(filter.CVEIDs, cveID) {
				out = append(out, cveEnv)
			}
			return out
		},
	}
	sbomWriterAfter := &recordingSupplyChainImpactWriter{}
	sbomPortAfter := &sbomProductFanOutStub{stubFanOut: &stubFanOut{}}
	sbomHandlerAfter := SupplyChainImpactHandler{
		FactLoader:             sbomLoaderAfter,
		Writer:                 sbomWriterAfter,
		FencingTokenIssuer:     &countingIssuer{},
		FanOut:                 sbomPortAfter,
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}
	stampPayload := map[string]any{
		PayloadKeyFanOutOrigin: map[string]any{
			"scope_id":      port.origins[0].SourceScopeID,
			"generation_id": port.origins[0].SourceGenerationID,
			"intent_id":     port.origins[0].SourceIntentID,
			"cves":          []any{FanOutStampSentinel},
		},
	}
	if _, err := sbomHandlerAfter.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-sbom-a-t3",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      sbomScopeMatch,
		GenerationID: "gen-sbom-a-1",
		AttemptCount: 1,
		Payload:      stampPayload,
	}); err != nil {
		t.Fatalf("reopened SBOM pass error = %v", err)
	}
	if sbomWriterAfter.calls != 1 || len(sbomWriterAfter.write.Findings) != 1 {
		t.Fatalf("expected 1 derived finding after reopen, got calls=%d findings=%+v", sbomWriterAfter.calls, sbomWriterAfter.write.Findings)
	}
	got := sbomWriterAfter.write.Findings[0]
	if got.CVEID != cveID || got.Status != SupplyChainImpactAffectedDerived || got.Confidence != "derived_product" || got.SubjectDigest != digestA {
		t.Fatalf("unexpected finding: %+v", got)
	}
	if len(sbomPortAfter.reopened) != 0 || len(sbomPortAfter.sbomCalls) != 0 {
		t.Fatalf("one-hop reopened SBOM pass must not fan out again: reopened=%v sbomCalls=%v", sbomPortAfter.reopened, sbomPortAfter.sbomCalls)
	}
}

// TestSBOMProductFanOutSkipsUnboundedAndNonProbeReachableEdgeCases pins:
//   - Unbounded NVD wildcards never trigger SBOM-holder discovery or reopens.
//   - #11743 edge case (1): >= 2 concrete tail attrs where NVD uses a 1-attr
//     subset dropped by the <= 4 probe cap does not spuriously reopen.
//   - #11743 edge case (2): NVD `-` (NA) tail attribute against `*`-tail component
//     does not spuriously reopen when not probe-reachable.
//   - Probe-reachable concrete tails (e.g. exact-tail or all-star NVD) DO reopen.
func TestSBOMProductFanOutSkipsUnboundedAndNonProbeReachableEdgeCases(t *testing.T) {
	t.Parallel()

	const nvdScope = "vuln-intel://nvd/cve"

	t.Run("unbounded wildcard makes zero SBOM-holder queries", func(t *testing.T) {
		t.Parallel()
		cveEnv := testutil.VulnerabilityCVEFact("cve-unb", "CVE-2026-9744", 7.0)
		cveEnv.ScopeID = nvdScope
		prodEnv := testutil.VulnerabilityAffectedProductFact("prod-unb", "CVE-2026-9744", "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", "mc-unb", true)
		prodEnv.ScopeID = nvdScope

		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://image/a", CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*", Version: "3.0.11"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             &changeWriter{result: SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-9744"}}},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-unb", Domain: reducercontract.DomainSupplyChainImpact, ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(port.sbomCalls) != 0 || len(port.reopened) != 0 {
			t.Fatalf("unbounded wildcard queried/reopened SBOMs: calls=%v reopened=%v", port.sbomCalls, port.reopened)
		}
	})

	t.Run("edge cases (1) and (2) avoid spurious reopens while probe-reachable tails reopen", func(t *testing.T) {
		t.Parallel()
		cve1 := testutil.VulnerabilityCVEFact("cve-e1", "CVE-2026-9745", 7.5)
		cve1.ScopeID = nvdScope
		// Edge case (1): NVD specifies only slot 0 (sp1); component has 3 concrete tails (sp1, pro, en).
		prodE1 := testutil.VulnerabilityAffectedProductWithRangeFact("prod-e1", "CVE-2026-9745", "cpe:2.3:a:vendor1:app1:*:sp1:*:*:*:*:*:*", "mc-e1", true, "1.0.0", "", "", "2.0.0")
		prodE1.ScopeID = nvdScope

		cve2 := testutil.VulnerabilityCVEFact("cve-e2", "CVE-2026-9746", 7.5)
		cve2.ScopeID = nvdScope
		// Edge case (2): NVD specifies `-` (NA) in update slot; component has `*`.
		prodE2 := testutil.VulnerabilityAffectedProductWithRangeFact("prod-e2", "CVE-2026-9746", "cpe:2.3:a:vendor2:app2:*:-:*:*:*:*:*:*", "mc-e2", true, "1.0.0", "", "", "2.0.0")
		prodE2.ScopeID = nvdScope

		cve3 := testutil.VulnerabilityCVEFact("cve-e3", "CVE-2026-9747", 7.5)
		cve3.ScopeID = nvdScope
		// Probe-reachable concrete tail (top slot of 2 concrete tails: target_sw=wordpress).
		prodE3 := testutil.VulnerabilityAffectedProductWithRangeFact("prod-e3", "CVE-2026-9747", "cpe:2.3:a:vendor3:app3:*:*:*:*:*:wordpress:*:*", "mc-e3", true, "1.0.0", "", "", "2.0.0")
		prodE3.ScopeID = nvdScope

		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://edge-1", CPE: "cpe:2.3:a:vendor1:app1:1.5.0:sp1:pro:en:*:*:*:*", Version: "1.5.0"},
				{ScopeID: "sbom://edge-2", CPE: "cpe:2.3:a:vendor2:app2:1.5.0:*:*:*:*:*:*:*", Version: "1.5.0"},
				{ScopeID: "sbom://reachable-3", CPE: "cpe:2.3:a:vendor3:app3:1.5.0:sp1:*:*:*:wordpress:*:*", Version: "1.5.0"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader: &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cve1, prodE1, cve2, prodE2, cve3, prodE3}},
			Writer: &changeWriter{result: SupplyChainImpactWriteResult{
				ChangedCVEIDs: []string{"CVE-2026-9745", "CVE-2026-9746", "CVE-2026-9747"},
			}},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-edges", Domain: reducercontract.DomainSupplyChainImpact, ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !slices.Equal(port.reopened, []string{"sbom://reachable-3"}) {
			t.Fatalf("reopened = %v, want only probe-reachable [sbom://reachable-3]", port.reopened)
		}
	})
}

// TestSBOMProductFanOutPrefilterAndErrorContract pins:
//   - A holder already queued for a scoped pass on another CVE is NOT dropped by
//     prefilter when also matched as an SBOM product holder (must widen to full).
//   - A FindSBOMProductHolderCandidates error fails the pass as retryable
//     supply_chain_impact_fanout_failed so no SBOM holder is silently dropped.
//   - Crash recovery (fanout_owed + RecoveryCVEIDs) recovers SBOM product holders.
func TestSBOMProductFanOutPrefilterAndErrorContract(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		cveID           = "CVE-2026-9748"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)
	cveEnv := testutil.VulnerabilityCVEFact("cve-9748", cveID, 8.0)
	cveEnv.ScopeID = nvdScope
	prodEnv := testutil.VulnerabilityAffectedProductWithRangeFact("prod-9748", cveID, opensslWildcard, "mc-9748", true, "3.0.0", "", "", "3.0.12")
	prodEnv.ScopeID = nvdScope

	t.Run("queued scoped holder is widened to full pass, not prefiltered out", func(t *testing.T) {
		t.Parallel()
		port := &sbomProductFanOutStub{
			stubFanOut:   &stubFanOut{holders: []string{"sbom://shared", "finding://only"}},
			queuedScoped: map[string]bool{"sbom://shared": true, "finding://only": true},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://shared", CPE: opensslInRange, Version: "3.0.11"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             &changeWriter{result: SupplyChainImpactWriteResult{ChangedCVEIDs: []string{cveID}}},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-prefilter", Domain: reducercontract.DomainSupplyChainImpact, ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 1,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		// finding://only is already queued for a covering scoped pass -> dropped;
		// sbom://shared is matched as SBOM product holder -> must NOT be dropped and
		// must reopen with the unbounded sentinel stamp ["*"].
		if !slices.Equal(port.reopened, []string{"sbom://shared"}) {
			t.Fatalf("reopened = %v, want [sbom://shared]", port.reopened)
		}
		if len(port.origins) != 1 || !slices.Equal(port.origins[0].CVEIDs, []string{FanOutStampSentinel}) {
			t.Fatalf("origin = %+v, want sentinel stamp", port.origins)
		}
	})

	t.Run("SBOM holder read failure fails pass as retryable fan-out error", func(t *testing.T) {
		t.Parallel()
		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{},
			sbomErr:    errors.New("db timeout"),
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             &changeWriter{result: SupplyChainImpactWriteResult{ChangedCVEIDs: []string{cveID}}},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		_, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-err", Domain: reducercontract.DomainSupplyChainImpact, ScopeID: nvdScope, GenerationID: "g1", AttemptCount: 1,
		})
		if err == nil {
			t.Fatal("Handle() error = nil, want retryable fan-out error")
		}
		var classified interface {
			Retryable() bool
			FailureClass() string
		}
		if !errors.As(err, &classified) || !classified.Retryable() || classified.FailureClass() != SupplyChainImpactFanOutFailureClass {
			t.Fatalf("err = %v, want retryable %q", err, SupplyChainImpactFanOutFailureClass)
		}
	})

	t.Run("crash recovery recovers SBOM product holders via RecoveryCVEIDs", func(t *testing.T) {
		t.Parallel()
		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{payload: map[string]any{PayloadKeyFanOutOwed: true}},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://recovered", CPE: opensslInRange, Version: "3.0.11"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             &changeWriter{result: SupplyChainImpactWriteResult{RecoveryCVEIDs: []string{cveID}}},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-rec",
			Domain:       reducercontract.DomainSupplyChainImpact,
			ScopeID:      nvdScope,
			GenerationID: "g1",
			AttemptCount: 2,
			Payload:      port.payload,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !slices.Equal(port.reopened, []string{"sbom://recovered"}) {
			t.Fatalf("reopened = %v, want [sbom://recovered]", port.reopened)
		}
	})
}
