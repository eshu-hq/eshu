// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// TestProjectSBOMComponentsTombstonedDocumentRetractsItsComponents proves a
// tombstoned sbom.document lists its document for replacement with no live
// components, so the store prunes every stored component of the retracted
// document under the tombstone's fence instead of leaving them orphaned.
func TestProjectSBOMComponentsTombstonedDocumentRetractsItsComponents(t *testing.T) {
	writer := &recordingWriter{}
	retracted := envelope("d-a", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"})
	retracted.IsTombstone = true
	retracted.FencingToken = 7
	if _, err := NewProjector(writer, nil).ProjectSBOMComponents(context.Background(), SBOMRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: []facts.Envelope{retracted},
	}); err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(writer.sbom) != 1 {
		t.Fatalf("writes = %d, want 1 so the store can prune the retracted document", len(writer.sbom))
	}
	write := writer.sbom[0]
	if len(write.Components) != 0 {
		t.Fatalf("components = %+v, want none", write.Components)
	}
	if len(write.Documents) != 1 || write.Documents[0].DocumentID != "doc-a" || write.Documents[0].Token != 7 {
		t.Fatalf("replaced documents = %+v, want doc-a at the tombstone fence (token 7)", write.Documents)
	}
}

// TestProjectSBOMComponentsDuplicateDocumentKeepsMaxFence proves duplicate
// sbom.document facts for one document_id in a generation keep the highest
// (fencing_token, observed_at) as the prune fence, whatever their order.
func TestProjectSBOMComponentsDuplicateDocumentKeepsMaxFence(t *testing.T) {
	newer := envelope("d-new", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"})
	newer.FencingToken = 9
	older := envelope("d-old", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"})
	older.FencingToken = 3
	sameTokenLater := envelope("d-later", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"})
	sameTokenLater.FencingToken = 9
	sameTokenLater.ObservedAt = observed.Add(time.Minute)

	for name, order := range map[string][]facts.Envelope{
		"newer first":  {newer, older},
		"older first":  {older, newer},
		"later second": {sameTokenLater, newer, older},
	} {
		t.Run(name, func(t *testing.T) {
			writer := &recordingWriter{}
			if _, err := NewProjector(writer, nil).ProjectSBOMComponents(context.Background(), SBOMRequest{
				ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: order,
			}); err != nil {
				t.Fatalf("project: %v", err)
			}
			docs := writer.sbom[0].Documents
			if len(docs) != 1 || docs[0].Token != 9 {
				t.Fatalf("documents = %+v, want one doc-a fence at token 9", docs)
			}
			if name == "later second" && !docs[0].ObservedAt.Equal(sameTokenLater.ObservedAt) {
				t.Fatalf("observed_at = %s, want the later same-token fence %s", docs[0].ObservedAt, sameTokenLater.ObservedAt)
			}
		})
	}
}
