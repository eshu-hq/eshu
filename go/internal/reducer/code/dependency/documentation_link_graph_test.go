// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
)

type recordingDocumentGraphWriter struct {
	writes []docgraph.Write
	err    error
}

func (r *recordingDocumentGraphWriter) WriteDocumentGraph(_ context.Context, w docgraph.Write) (docgraph.WriteStats, error) {
	r.writes = append(r.writes, w)
	return docgraph.WriteStats{}, r.err
}

func confluenceGenerationFacts() []facts.Envelope {
	observed := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	return []facts.Envelope{
		{
			FactKind: docs.DocumentFactKind, GenerationID: "gen-1", FencingToken: 1, ObservedAt: observed,
			Payload: map[string]any{"document_id": "doc:confluence:1001", "canonical_uri": "https://wiki.invalid/1001"},
		},
		{
			FactKind: docs.LinkFactKind, GenerationID: "gen-1", FencingToken: 1, ObservedAt: observed,
			Payload: map[string]any{
				"document_id": "doc:confluence:1001", "section_id": "s1", "link_id": "l1",
				"target_uri": "jira://OPS-12", "target_kind": "work_item",
			},
		},
		{
			FactKind: docs.LinkFactKind, GenerationID: "gen-1", FencingToken: 1, ObservedAt: observed,
			Payload: map[string]any{
				"document_id": "doc:confluence:1001", "section_id": "s1", "link_id": "l2",
				"target_uri": "https://github.com/acme/api", "target_kind": "repository",
			},
		},
	}
}

func documentationIntent() reducercontract.Intent {
	at := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	return reducercontract.Intent{
		IntentID: "intent-confluence", ScopeID: "confluence:acme", GenerationID: "gen-1",
		SourceSystem: "confluence", Domain: reducercontract.DomainDocumentationMaterialization,
		EnqueuedAt: at, AvailableAt: at, Status: reducercontract.IntentStatusPending,
	}
}

func TestDocumentationHandlerWritesLinkEdgesAndProjectsDocuments(t *testing.T) {
	t.Parallel()
	edges := &recordingDocumentationEdgeWriter{}
	graph := &recordingDocumentGraphWriter{}
	result, err := DocumentationEdgeMaterializationHandler{
		FactLoader:    &stubFactLoader{envelopes: confluenceGenerationFacts()},
		EdgeWriter:    edges,
		DocumentGraph: &docgraph.Projector{Writer: graph},
	}.Handle(context.Background(), documentationIntent())
	if err != nil {
		t.Fatal(err)
	}
	// The jira link writes nothing: REFERENCES_WORK_ITEM is not routed
	// until the work item side can re-trigger its resolution (#12263).
	if result.CanonicalWrites != 1 || len(edges.writeRows) != 1 {
		t.Fatalf("canonical writes = %d rows = %d, want only the repository link row", result.CanonicalWrites, len(edges.writeRows))
	}
	row := edges.writeRows[0].Payload
	if row["target_kind"] != docgraph.TargetKindRepositoryRemoteURL || row["target_entity_id"] != "https://github.com/acme/api" {
		t.Fatalf("link row = %#v", row)
	}
	if len(graph.writes) != 1 || len(graph.writes[0].Documents) != 1 || graph.writes[0].Sweep == nil {
		t.Fatalf("document graph writes = %+v", graph.writes)
	}
	if graph.writes[0].Documents[0].SourceURL != "https://wiki.invalid/1001" {
		t.Fatalf("document = %+v", graph.writes[0].Documents[0])
	}
}

func TestDocumentationHandlerFailsTheIntentWhenTheDocumentGraphFails(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("neo4j unavailable")
	_, err := DocumentationEdgeMaterializationHandler{
		FactLoader:    &stubFactLoader{envelopes: confluenceGenerationFacts()},
		EdgeWriter:    &recordingDocumentationEdgeWriter{},
		DocumentGraph: &docgraph.Projector{Writer: &recordingDocumentGraphWriter{err: sentinel}},
	}.Handle(context.Background(), documentationIntent())
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the writer error so the intent retries", err)
	}
}
