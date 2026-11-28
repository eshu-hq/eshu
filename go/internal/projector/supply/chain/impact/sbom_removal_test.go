// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestBuildSupplyChainImpactReducerIntentSBOMRemovalEnqueuesRetractingPass
// proves #11689 (AC #5 of #11097): when an SBOM scope activates a generation
// with only a parseable sbom.document, an empty generation, or a clean
// attestation-only generation, BuildSupplyChainImpactReducerIntent enqueues a
// supply_chain_impact intent so the reducer retracts stale findings and fans
// out to reopen foreign holders, while rejecting warning-bearing or
// unparseable scans.
func TestBuildSupplyChainImpactReducerIntentSBOMRemovalEnqueuesRetractingPass(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		scopeID    string
		envelopes  []facts.Envelope
		wantOK     bool
		wantFactID string
		wantReason string
		wantSource string
	}{
		{
			name:    "sbom.document only on sbom:// scope",
			scopeID: "sbom://example/image",
			envelopes: []facts.Envelope{
				{
					FactKind:      chain.SBOMDocumentFactKind,
					FactID:        "sbom-doc-1",
					CollectorKind: "sbom_attestation",
					SourceRef:     facts.Ref{SourceSystem: "sbom_attestation"},
					Payload: map[string]any{
						"document_id":  "doc-removed-1",
						"parse_status": "parsed",
					},
				},
			},
			wantOK:     true,
			wantFactID: "sbom-doc-1",
			wantReason: "SBOM document evidence observed",
			wantSource: "sbom_attestation",
		},
		{
			name:    "sbom.document only on sbom_attestation: scope",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind:      chain.SBOMDocumentFactKind,
					FactID:        "sbom-doc-2",
					CollectorKind: "sbom_attestation",
				},
			},
			wantOK:     true,
			wantFactID: "sbom-doc-2",
			wantReason: "SBOM document evidence observed",
			wantSource: "sbom_attestation",
		},
		{
			name:       "empty generation on sbom:// scope after document removal",
			scopeID:    "sbom://example/image",
			envelopes:  nil,
			wantOK:     true,
			wantFactID: "",
			wantReason: sbomEmptyRetractionReason,
			wantSource: "sbom_attestation",
		},
		{
			name:       "empty generation on sbom_attestation: scope after document removal",
			scopeID:    "sbom_attestation:example-org/api",
			envelopes:  nil,
			wantOK:     true,
			wantFactID: "",
			wantReason: sbomEmptyRetractionReason,
			wantSource: "sbom_attestation",
		},
		{
			name:    "clean attestation.statement only on sbom_attestation: scope retracts removed SBOM",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind:      chain.AttestationStatementFactKind,
					FactID:        "att-stmt-1",
					CollectorKind: "sbom_attestation",
					SourceRef:     facts.Ref{SourceSystem: "sbom_attestation"},
					Payload:       map[string]any{"parse_status": "parsed"},
				},
			},
			wantOK:     true,
			wantFactID: "att-stmt-1",
			wantReason: sbomAttestationOnlyRetractionReason,
			wantSource: "sbom_attestation",
		},
		{
			name:    "attestation.statement with sbom.warning does not retract prior evidence",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind: chain.AttestationStatementFactKind,
					FactID:   "att-stmt-1",
				},
				{
					FactKind: chain.SBOMWarningFactKind,
					FactID:   "sbom-warn-1",
					Payload:  map[string]any{"reason": "malformed_document"},
				},
			},
			wantOK: false,
		},
		{
			name:    "attestation.statement with scanner_worker.warning does not retract prior evidence",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind: chain.AttestationStatementFactKind,
					FactID:   "att-stmt-1",
				},
				{
					FactKind: facts.ScannerWorkerWarningFactKind,
					FactID:   "scanner-warn-1",
				},
			},
			wantOK: false,
		},
		{
			name:    "attestation.statement with unparseable sbom.document does not retract prior evidence",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind: chain.AttestationStatementFactKind,
					FactID:   "att-stmt-1",
				},
				{
					FactKind: chain.SBOMDocumentFactKind,
					FactID:   "sbom-doc-bad",
					Payload:  map[string]any{"parse_status": "unparseable"},
				},
			},
			wantOK: false,
		},
		{
			name:    "sbom.warning only does not retract prior evidence",
			scopeID: "sbom://example/image",
			envelopes: []facts.Envelope{
				{
					FactKind: chain.SBOMWarningFactKind,
					FactID:   "sbom-warn-1",
					Payload:  map[string]any{"reason": "malformed_document"},
				},
			},
			wantOK: false,
		},
		{
			name:    "scanner_worker.warning only on sbom:// scope does not retract prior evidence",
			scopeID: "sbom://example/image",
			envelopes: []facts.Envelope{
				{
					FactKind: facts.ScannerWorkerWarningFactKind,
					FactID:   "scanner-warn-1",
				},
			},
			wantOK: false,
		},
		{
			name:    "unparseable attestation.statement only does not retract prior evidence",
			scopeID: "sbom_attestation:example-org/api",
			envelopes: []facts.Envelope{
				{
					FactKind: chain.AttestationStatementFactKind,
					FactID:   "att-stmt-bad",
					Payload:  map[string]any{"parse_status": "malformed"},
				},
			},
			wantOK: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup(tc.envelopes)
			intent, ok := BuildSupplyChainImpactReducerIntent(tc.scopeID, "gen-2", lookup)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v (intent=%+v), want %v", ok, intent, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if intent.Domain != reducer.DomainSupplyChainImpact {
				t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainSupplyChainImpact)
			}
			if intent.EntityKey != "supply_chain_impact:"+tc.scopeID {
				t.Fatalf("EntityKey = %q, want %q", intent.EntityKey, "supply_chain_impact:"+tc.scopeID)
			}
			if intent.FactID != tc.wantFactID {
				t.Fatalf("FactID = %q, want %q", intent.FactID, tc.wantFactID)
			}
			if intent.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", intent.Reason, tc.wantReason)
			}
			if intent.SourceSystem != tc.wantSource {
				t.Fatalf("SourceSystem = %q, want %q", intent.SourceSystem, tc.wantSource)
			}
		})
	}
}

// TestBuildSupplyChainImpactReducerIntentUnparseableSBOMDocumentRejected pins
// that corrupt SBOM documents carrying an unparseable parse_status never
// trigger a retracting pass on their own (or with sbom.warning), while sibling
// valid SBOM evidence in the same generation still triggers normally.
func TestBuildSupplyChainImpactReducerIntentUnparseableSBOMDocumentRejected(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"unparseable", "parse_failed", "malformed", "invalid", "Unparseable"} {
		t.Run("alone/"+status, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup([]facts.Envelope{{
				FactKind: chain.SBOMDocumentFactKind,
				FactID:   "doc-bad-" + status,
				Payload:  map[string]any{"document_id": "doc-1", "parse_status": status},
			}})
			if intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-2", lookup); ok {
				t.Fatalf("queued intent %+v for unparseable sbom.document (%s)", intent, status)
			}
		})
		t.Run("with_warning/"+status, func(t *testing.T) {
			t.Parallel()
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				{
					FactKind: chain.SBOMDocumentFactKind,
					FactID:   "doc-bad-" + status,
					Payload:  map[string]any{"document_id": "doc-1", "parse_status": status},
				},
				{
					FactKind: chain.SBOMWarningFactKind,
					FactID:   "warn-1",
				},
			})
			if intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-2", lookup); ok {
				t.Fatalf("queued intent %+v for unparseable sbom.document + warning (%s)", intent, status)
			}
		})
	}

	t.Run("sibling valid sbom.component still triggers", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactKind: chain.SBOMDocumentFactKind,
				FactID:   "doc-bad",
				Payload:  map[string]any{"parse_status": "unparseable"},
			},
			{
				FactKind: chain.SBOMComponentFactKind,
				FactID:   "comp-good",
			},
		})
		intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-2", lookup)
		if !ok || intent.FactID != "comp-good" || intent.Reason != "SBOM package evidence observed" {
			t.Fatalf("got (%+v, %v), want comp-good / SBOM package evidence observed", intent, ok)
		}
	})

	t.Run("sibling valid sbom.document still triggers", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactKind: chain.SBOMDocumentFactKind,
				FactID:   "doc-bad",
				Payload:  map[string]any{"parse_status": "malformed"},
			},
			{
				FactKind: chain.SBOMDocumentFactKind,
				FactID:   "doc-good",
				Payload:  map[string]any{"parse_status": "parsed"},
			},
		})
		intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-2", lookup)
		if !ok || intent.FactID != "doc-good" || intent.Reason != "SBOM document evidence observed" {
			t.Fatalf("got (%+v, %v), want doc-good / SBOM document evidence observed", intent, ok)
		}
	})
}

// TestBuildSupplyChainImpactReducerIntentSBOMDocumentComponentOrder pins that
// FirstAcrossKinds chooses whichever of sbom.document or sbom.component
// appears earliest in original generation order.
func TestBuildSupplyChainImpactReducerIntentSBOMDocumentComponentOrder(t *testing.T) {
	t.Parallel()

	doc := facts.Envelope{FactKind: chain.SBOMDocumentFactKind, FactID: "sbom-doc-first"}
	comp := facts.Envelope{FactKind: chain.SBOMComponentFactKind, FactID: "sbom-comp-first"}

	t.Run("document before component", func(t *testing.T) {
		t.Parallel()
		intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-1", projectorintent.NewFactLookup([]facts.Envelope{doc, comp}))
		if !ok || intent.FactID != "sbom-doc-first" || intent.Reason != "SBOM document evidence observed" {
			t.Fatalf("got (%+v, %v), want sbom-doc-first", intent, ok)
		}
	})

	t.Run("component before document", func(t *testing.T) {
		t.Parallel()
		intent, ok := BuildSupplyChainImpactReducerIntent("sbom://example/image", "gen-1", projectorintent.NewFactLookup([]facts.Envelope{comp, doc}))
		if !ok || intent.FactID != "sbom-comp-first" || intent.Reason != "SBOM package evidence observed" {
			t.Fatalf("got (%+v, %v), want sbom-comp-first", intent, ok)
		}
	})
}
