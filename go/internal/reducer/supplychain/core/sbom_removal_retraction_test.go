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
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/suppress"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

type statefulImpactStore struct {
	findingsByScope map[string][]SupplyChainImpactFinding
}

func (s *statefulImpactStore) WriteSupplyChainImpactFindings(
	_ context.Context,
	write SupplyChainImpactWrite,
) (SupplyChainImpactWriteResult, error) {
	if s.findingsByScope == nil {
		s.findingsByScope = make(map[string][]SupplyChainImpactFinding)
	}
	prev := s.findingsByScope[write.ScopeID]
	changedSet := make(map[string]struct{})
	prevIDs := make(map[string]struct{}, len(prev))
	for _, f := range prev {
		prevIDs[f.CVEID] = struct{}{}
	}
	nextIDs := make(map[string]struct{}, len(write.Findings))
	for _, f := range write.Findings {
		nextIDs[f.CVEID] = struct{}{}
		if _, existed := prevIDs[f.CVEID]; !existed {
			changedSet[f.CVEID] = struct{}{}
		}
	}
	retracted := 0
	for id := range prevIDs {
		if _, kept := nextIDs[id]; !kept {
			changedSet[id] = struct{}{}
			retracted++
		}
	}
	changed := make([]string, 0, len(changedSet))
	for id := range changedSet {
		changed = append(changed, id)
	}
	slices.Sort(changed)
	s.findingsByScope[write.ScopeID] = append([]SupplyChainImpactFinding(nil), write.Findings...)
	return SupplyChainImpactWriteResult{
		CanonicalWrites:       suppress.SupplyChainImpactCanonicalWrites(write.Findings),
		FactsWritten:          len(write.Findings),
		FactsRetracted:        retracted,
		ChangedCVEIDs:         changed,
		IdentityChangedCVEIDs: changed,
		IdentityReported:      true,
	}, nil
}

// TestSBOMDocumentRemovalRetractsOwnAndReopensForeignHolders is the #11689
// end-to-end retraction proof: when an SBOM scope transitions from a
// component-bearing generation to either an sbom.document-only generation or
// an empty generation, BuildSupplyChainImpactReducerIntent enqueues a
// retracting pass; SupplyChainImpactHandler retracts the SBOM scope's own
// findings, fans out to reopen the foreign vulnerability scope holding
// findings anchored solely through the removed SBOM document, and re-running
// the reopened foreign scope retracts its stale findings too.
func TestSBOMDocumentRemovalRetractsOwnAndReopensForeignHolders(t *testing.T) {
	t.Parallel()

	const (
		sbomScope = "sbom://example/web"
		vulnScope = "vuln-intel://osv/npm/slot-01"
		docID     = "doc-web-1"
		digest    = "sha256:web-img-1"
		repoID    = "repo://example/web"
		pkgID     = "npm://registry.npmjs.org/express"
		purl      = "pkg:npm/express@4.17.0"
		cveID     = "CVE-2026-8101"
	)

	docFact := withScopeID(facts.Envelope{
		FactID:        "sbom-doc-1",
		FactKind:      chain.SBOMDocumentFactKind,
		CollectorKind: "sbom_attestation",
		SourceRef:     facts.Ref{SourceSystem: "sbom_attestation"},
		Payload:       map[string]any{"document_id": docID},
	}, sbomScope)
	comp := withScopeID(testutil.SBOMComponentImpactFactWithPackageIDVersion("comp-express", docID, purl, pkgID, "4.17.0"), sbomScope)
	att := withScopeID(testutil.SBOMAttachmentImpactFact("att-web", docID, digest), sbomScope)
	img := withScopeID(testutil.ContainerImageIdentityImpactFact("img-web", digest, repoID), sbomScope)
	cveRec := withScopeID(testutil.VulnerabilityCVEFact("cve-8101", cveID, 8.5), vulnScope)
	aff := withScopeID(testutil.VulnerabilityAffectedPackageFact("aff-8101", cveID, pkgID, "npm", "express", "4.0.0", "4.19.2"), vulnScope)

	attStmt := withScopeID(facts.Envelope{
		FactID:        "att-stmt-1",
		FactKind:      chain.AttestationStatementFactKind,
		CollectorKind: "sbom_attestation",
		SourceRef:     facts.Ref{SourceSystem: "sbom_attestation"},
		Payload:       map[string]any{"parse_status": "parsed"},
	}, sbomScope)

	for _, tc := range []struct {
		name     string
		gen2Fact []facts.Envelope
	}{
		// Keep att (reducer_sbom_attestation_attachment) and img active in the
		// document-only case so supplyChainImpactFilter exercises its real
		// DocumentIDs/SubjectDigests expansion path with zero sbom.component facts.
		{name: "sbom.document only (components removed, attachment remains)", gen2Fact: []facts.Envelope{docFact, att, img}},
		{name: "clean attestation.statement only (SBOM document removed)", gen2Fact: []facts.Envelope{attStmt}},
		{name: "empty generation (SBOM document removed)", gen2Fact: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store := &statefulImpactStore{}
			var token int64
			fencer := stubFencingTokenIssuerFunc(func(context.Context) (int64, error) {
				token++
				return token, nil
			})
			now := func() time.Time { return time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC) }

			// Generation 1: both sbomScope and foreign vulnScope establish findings for cveID.
			gen1Universe := []facts.Envelope{docFact, comp, att, img, cveRec, aff}
			runPass := func(scopeID, genID string, scopeFacts, universe []facts.Envelope, fanOut SupplyChainImpactFanOut) {
				t.Helper()
				h := SupplyChainImpactHandler{
					FactLoader: &stubSupplyChainImpactFactLoader{
						scopeFacts:      scopeFacts,
						activeForFilter: packageBoundLoader(universe),
					},
					Writer:                store,
					FencingTokenIssuer:    fencer,
					FanOut:                fanOut,
					PackageExpansionBound: &SupplyChainImpactPackageExpansionBound{},
					Now:                   now,
				}
				_, err := h.Handle(context.Background(), reducercontract.Intent{
					IntentID:     "intent-" + scopeID + "-" + genID,
					ScopeID:      scopeID,
					GenerationID: genID,
					Domain:       reducercontract.DomainSupplyChainImpact,
					Payload:      map[string]any{"entity_key": "supply_chain_impact:" + scopeID},
				})
				if err != nil {
					t.Fatalf("Handle(%s, %s) error = %v", scopeID, genID, err)
				}
			}

			runPass(sbomScope, "gen-1", []facts.Envelope{docFact, comp, att, img}, gen1Universe, nil)
			runPass(vulnScope, "gen-1", []facts.Envelope{cveRec, aff}, gen1Universe, nil)
			if len(store.findingsByScope[sbomScope]) != 1 || len(store.findingsByScope[vulnScope]) != 1 {
				t.Fatalf("gen-1 findings = sbom:%d vuln:%d, want 1 each",
					len(store.findingsByScope[sbomScope]), len(store.findingsByScope[vulnScope]))
			}

			// Generation 2: SBOM scope removes its components (document-only or empty).
			// Projector intent admission for both shapes is pinned in
			// projector/supply/chain/impact/intents_test.go and
			// projector/runtime/supply_chain_impact_projection_test.go; here we drive
			// the resulting supply_chain_impact pass end-to-end through the reducer
			// writer and holder fan-out into the reopened foreign vulnerability scope.
			gen2Universe := append(append([]facts.Envelope(nil), tc.gen2Fact...), cveRec, aff)
			fanOut := &stubFanOut{holders: []string{vulnScope}}
			runPass(sbomScope, "gen-2", tc.gen2Fact, gen2Universe, fanOut)

			if got := len(store.findingsByScope[sbomScope]); got != 0 {
				t.Fatalf("sbomScope gen-2 findings = %d, want 0 (own finding retracted)", got)
			}
			if !slices.Contains(fanOut.reopened, vulnScope) {
				t.Fatalf("fan-out reopened = %v, want foreign holder %q reopened", fanOut.reopened, vulnScope)
			}

			// Reopened foreign vulnerability scope re-runs against Gen 2 active evidence.
			runPass(vulnScope, "gen-1", []facts.Envelope{cveRec, aff}, gen2Universe, nil)
			if got := len(store.findingsByScope[vulnScope]); got != 0 {
				t.Fatalf("foreign vulnScope findings after reopen = %d, want 0 (stale finding retracted)", got)
			}
		})
	}
}

type stubFencingTokenIssuerFunc func(context.Context) (int64, error)

func (f stubFencingTokenIssuerFunc) NextSupplyChainImpactFencingToken(ctx context.Context) (int64, error) {
	return f(ctx)
}
