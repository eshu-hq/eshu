// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestRealWriterUnanchoredNVDAffectedProductReopensSBOMHolder pins #11743 P0:
// an NVD scope carrying only vulnerability.cve + wildcard
// vulnerability.affected_product has zero owned anchors, so the real
// PostgresSupplyChainImpactWriter writes 0 finding rows. The writer MUST still
// diff vulnerability.affected_product across generations and emit the changed
// CVE IDs into ChangedCVEIDs / IdentityChangedCVEIDs (recording fanout_owed),
// so fanOutHolders runs collectSBOMProductHolders and reopens matching SBOM
// scopes.
func TestRealWriterUnanchoredNVDAffectedProductReopensSBOMHolder(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		sbomScopeMatch  = "sbom://image/app-a"
		cveID           = "CVE-2026-9751"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)

	cveEnv := vulnerabilityCVEFact("cve-9751", cveID, 8.6)
	cveEnv.ScopeID = nvdScope
	prodEnv := vulnerabilityAffectedProductWithRangeFact(
		"prod-9751", cveID, opensslWildcard, "mc-9751", true,
		"3.0.0", "", "", "3.0.12",
	)
	prodEnv.ScopeID = nvdScope

	beginner, state := wireBeginner()
	state.candidates = []suppressionGeneration{
		wireGen("gen-nvd-1", 1, false, false),
	}
	state.affectedProductWholeGen = [][2]string{{cveID, ""}}
	port := &sbomProductFanOutStub{
		stubFanOut: &stubFanOut{payload: map[string]any{}},
		sbomCandidates: []SBOMProductHolderCandidate{
			{ScopeID: sbomScopeMatch, CPE: opensslInRange, Version: "3.0.11"},
		},
	}
	h := SupplyChainImpactHandler{
		FactLoader: &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
		Writer: PostgresSupplyChainImpactWriter{
			DB:  beginner,
			Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
		},
		FencingTokenIssuer:     &countingIssuer{},
		FanOut:                 port,
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}

	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-nvd-real-writer",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      nvdScope,
		GenerationID: "gen-nvd-1",
		AttemptCount: 1,
		Payload:      port.payload,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !slices.Equal(port.reopened, []string{sbomScopeMatch}) {
		t.Fatalf("reopened = %v, want [%s] (real writer must emit affected_product CVE into ChangedCVEIDs)", port.reopened, sbomScopeMatch)
	}
	if len(port.origins) != 1 || !slices.Equal(port.origins[0].CVEIDs, []string{FanOutStampSentinel}) {
		t.Fatalf("origins = %+v, want [%s]", port.origins, FanOutStampSentinel)
	}
	if len(state.all) == 0 || !slices.Contains([]string{chain.VulnerabilityAffectedProductFactKind}, prodEnv.FactKind) {
		t.Fatalf("expected real writer transaction to execute")
	}
}

// TestAffectedProductDiffContract pins the writer-level diff matrix (#11743):
//   - Unchanged rescan emits zero diff and zero owed markers (no fleet storm).
//   - Modified/retracted affected_product emits both current and prior CVE IDs,
//     records fanout_owed, and reopens existing finding holders via FindHolderScopes.
//   - Duplicate delivery skips the diff; crash recovery (Recovery=true) replays it.
//   - Stamped one-hop first pass of an NVD generation still fans out AffectedProductCVEIDs.
//   - Non-affected-product scopes (EPSS, KEV, {CVE, AffectedPackage}) run zero diff SQL.
func TestAffectedProductDiffContract(t *testing.T) {
	t.Parallel()

	const (
		nvdScope        = "vuln-intel://nvd/cve"
		cveID           = "CVE-2026-9752"
		priorCVEID      = "CVE-2026-9753"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)

	t.Run("unchanged rescan produces zero diff and zero fan-out", func(t *testing.T) {
		t.Parallel()
		cveEnv := vulnerabilityCVEFact("cve-9752", cveID, 8.0)
		cveEnv.ScopeID = nvdScope
		prodEnv := vulnerabilityAffectedProductWithRangeFact("prod-9752", cveID, opensslWildcard, "mc-9752", true, "3.0.0", "", "", "3.0.12")
		prodEnv.ScopeID = nvdScope

		beginner, state := wireBeginner()
		state.candidates = []suppressionGeneration{
			wireGen("gen-nvd-1", 1, true, false),
			wireGen("gen-nvd-2", 2, false, false),
		}
		state.affectedProductDiffPairs = map[[2]string][][2]string{} // identical payload -> empty diff
		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{payload: map[string]any{}},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://image/app-a", CPE: opensslInRange, Version: "3.0.11"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             PostgresSupplyChainImpactWriter{DB: beginner, Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-unchanged", Domain: reducercontract.DomainSupplyChainImpact,
			ScopeID: nvdScope, GenerationID: "gen-nvd-2", AttemptCount: 1, Payload: port.payload,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(port.sbomCalls) != 0 || len(port.reopened) != 0 {
			t.Fatalf("unchanged rescan fanned out: sbomCalls=%v reopened=%v", port.sbomCalls, port.reopened)
		}
		if _, owed := port.payload[PayloadKeyFanOutOwed]; owed {
			t.Fatalf("unchanged rescan recorded fanout_owed")
		}
	})

	t.Run("retracted affected_product reopens existing finding holder via FindHolderScopes", func(t *testing.T) {
		t.Parallel()
		// Current generation removed affected_product, leaving only vulnerability.cve.
		cveEnv := vulnerabilityCVEFact("cve-9753", priorCVEID, 8.0)
		cveEnv.ScopeID = nvdScope

		beginner, state := wireBeginner()
		state.candidates = []suppressionGeneration{
			wireGen("gen-nvd-1", 1, true, false),
			wireGen("gen-nvd-2", 2, false, false),
		}
		state.affectedProductDiffPairs = map[[2]string][][2]string{
			{"gen-nvd-1", "gen-nvd-2"}: {{"", priorCVEID}},
		}
		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{
				holders: []string{"sbom://image/converged-holder"},
				payload: map[string]any{},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv}},
			Writer:             PostgresSupplyChainImpactWriter{DB: beginner, Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-retract", Domain: reducercontract.DomainSupplyChainImpact,
			ScopeID: nvdScope, GenerationID: "gen-nvd-2", AttemptCount: 1, Payload: port.payload,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !slices.Equal(port.reopened, []string{"sbom://image/converged-holder"}) {
			t.Fatalf("reopened = %v, want [sbom://image/converged-holder]", port.reopened)
		}
		if len(port.origins) != 1 || !slices.Equal(port.origins[0].CVEIDs, []string{priorCVEID}) {
			t.Fatalf("origin = %+v, want bounded [%s]", port.origins, priorCVEID)
		}
	})

	t.Run("duplicate skips diff while recovery replays it", func(t *testing.T) {
		t.Parallel()
		for _, recovery := range []bool{false, true} {
			beginner, state := wireBeginner()
			state.candidates = []suppressionGeneration{
				wireGen("gen-nvd-1", 1, true, false),
				wireGen("gen-nvd-2", 2, true, false),
			}
			state.affectedProductDiffPairs = map[[2]string][][2]string{
				{"gen-nvd-1", "gen-nvd-2"}: {{cveID, ""}},
			}
			write := wireWrite()
			write.ScopeID = nvdScope
			write.GenerationID = "gen-nvd-2"
			write.ScopeFactKinds = []string{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedProductFactKind}
			write.Findings = nil
			write.Recovery = recovery
			res, err := (PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write)
			if err != nil {
				t.Fatalf("recovery=%v WriteSupplyChainImpactFindings() error = %v", recovery, err)
			}
			if recovery {
				if !slices.Equal(res.ChangedCVEIDs, []string{cveID}) || !slices.Equal(res.AffectedProductCVEIDs, []string{cveID}) {
					t.Fatalf("recovery=true ChangedCVEIDs=%v AffectedProductCVEIDs=%v, want [%s]", res.ChangedCVEIDs, res.AffectedProductCVEIDs, cveID)
				}
			} else if len(res.ChangedCVEIDs) != 0 || len(res.AffectedProductCVEIDs) != 0 {
				t.Fatalf("recovery=false duplicate emitted ChangedCVEIDs=%v AffectedProductCVEIDs=%v, want empty", res.ChangedCVEIDs, res.AffectedProductCVEIDs)
			}
		}
	})

	t.Run("stamped one-hop first pass of NVD generation still fans out affected_product", func(t *testing.T) {
		t.Parallel()
		cveEnv := vulnerabilityCVEFact("cve-9752", cveID, 8.0)
		cveEnv.ScopeID = nvdScope
		prodEnv := vulnerabilityAffectedProductWithRangeFact("prod-9752", cveID, opensslWildcard, "mc-9752", true, "3.0.0", "", "", "3.0.12")
		prodEnv.ScopeID = nvdScope

		beginner, state := wireBeginner()
		state.candidates = []suppressionGeneration{wireGen("gen-nvd-1", 1, false, false)}
		state.affectedProductWholeGen = [][2]string{{cveID, ""}}
		port := &sbomProductFanOutStub{
			stubFanOut: &stubFanOut{payload: map[string]any{
				PayloadKeyFanOutOrigin: map[string]any{
					"scope_id": "scope:epss", "generation_id": "g0", "intent_id": "i0",
					"cves": []any{FanOutStampSentinel},
				},
			}},
			sbomCandidates: []SBOMProductHolderCandidate{
				{ScopeID: "sbom://image/app-a", CPE: opensslInRange, Version: "3.0.11"},
			},
		}
		h := SupplyChainImpactHandler{
			FactLoader:         &stubSupplyChainImpactFactLoader{scopeFacts: []facts.Envelope{cveEnv, prodEnv}},
			Writer:             PostgresSupplyChainImpactWriter{DB: beginner},
			FencingTokenIssuer: &countingIssuer{},
			FanOut:             port,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "intent-onehop-nvd", Domain: reducercontract.DomainSupplyChainImpact,
			ScopeID: nvdScope, GenerationID: "gen-nvd-1", AttemptCount: 1, Payload: port.payload,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !slices.Equal(port.reopened, []string{"sbom://image/app-a"}) {
			t.Fatalf("reopened = %v, want [sbom://image/app-a]", port.reopened)
		}
	})

	t.Run("non-affected-product scopes issue zero affected_product diff queries", func(t *testing.T) {
		t.Parallel()
		for _, kinds := range [][]string{
			{chain.VulnerabilityEPSSScoreFactKind},
			{chain.VulnerabilityKnownExploitedFactKind},
			{chain.VulnerabilityCVEFactKind, chain.VulnerabilityAffectedPackageFactKind},
		} {
			beginner, state := wireBeginner()
			write := wireWrite()
			write.ScopeFactKinds = kinds
			write.Findings = nil
			if _, err := (PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
				t.Fatalf("kinds %v error = %v", kinds, err)
			}
			for _, q := range recordedQueries(state) {
				if q == selectAffectedProductDiffPairQuery || q == selectAffectedProductWholeGenerationQuery {
					t.Fatalf("kinds %v issued affected_product diff query", kinds)
				}
			}
		}
	})
}
