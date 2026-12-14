// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func documentFact(id, uri string, token int64, observed time.Time, tombstone bool) facts.Envelope {
	return facts.Envelope{
		FactKind:     docs.DocumentFactKind,
		GenerationID: "gen-2",
		FencingToken: token,
		ObservedAt:   observed,
		IsTombstone:  tombstone,
		Payload: map[string]any{
			"document_id":   id,
			"source_id":     "src-1",
			"external_id":   "1001",
			"revision_id":   "7",
			"title":         "Checkout runbook",
			"canonical_uri": uri,
			"document_type": "page",
			"labels":        []string{"runbook"},
			"owner_refs":    []map[string]any{{"kind": "user", "id": "u-1"}},
		},
	}
}

func linkFact(docID, sectionID, linkID, uri, kind string) facts.Envelope {
	payload := map[string]any{
		"document_id": docID,
		"link_id":     linkID,
		"target_uri":  uri,
		"target_kind": kind,
	}
	if sectionID != "" {
		payload["section_id"] = sectionID
	}
	return facts.Envelope{FactKind: docs.LinkFactKind, Payload: payload}
}

func TestBuildWriteProjectsDocumentNodeWithFenceAndNoOwnerData(t *testing.T) {
	write, stats := BuildWrite([]facts.Envelope{
		documentFact("doc:confluence:1001", "  https://wiki.example.invalid/x/1001  ", 3, t0, false),
	}, "scope-1", "gen-2", DeltaDocuments{})
	if stats.UndecodableSkipped != 0 || len(write.Documents) != 1 {
		t.Fatalf("documents = %d, stats = %+v", len(write.Documents), stats)
	}
	doc := write.Documents[0]
	if doc.UID != DocumentUID("doc:confluence:1001") || doc.UID != "docdocument:doc:confluence:1001" {
		t.Fatalf("uid = %q", doc.UID)
	}
	if doc.SourceURL != "https://wiki.example.invalid/x/1001" {
		t.Fatalf("source url = %q, want trimmed canonical uri", doc.SourceURL)
	}
	want := Fence{GenerationID: "gen-2", Token: 3, ObservedAt: t0}
	if doc.Fence != want {
		t.Fatalf("fence = %+v, want %+v", doc.Fence, want)
	}
	if _, ok := doc.Properties["owner_refs"]; ok {
		t.Fatal("owner_refs must never reach a graph property")
	}
	if doc.Properties["title"] != "Checkout runbook" || doc.Properties["source_url"] != doc.SourceURL {
		t.Fatalf("properties = %#v", doc.Properties)
	}
	if write.Sweep == nil || !reflect.DeepEqual(write.Sweep.Keep, []string{doc.UID}) || write.Sweep.Fence != want {
		t.Fatalf("complete generation sweep = %+v", write.Sweep)
	}
}

func TestBuildWriteKeepsTheWinningFenceForOneDocument(t *testing.T) {
	write, _ := BuildWrite([]facts.Envelope{
		documentFact("doc-1", "https://a.invalid", 5, t0, false),
		documentFact("doc-1", "https://stale.invalid", 4, t0.Add(time.Hour), false),
	}, "scope-1", "gen-2", DeltaDocuments{})
	if len(write.Documents) != 1 || write.Documents[0].SourceURL != "https://a.invalid" {
		t.Fatalf("documents = %+v, want only the higher-token fact", write.Documents)
	}
}

func TestBuildWriteTombstoneWinningDeletesTheDocument(t *testing.T) {
	write, _ := BuildWrite([]facts.Envelope{
		documentFact("doc-1", "https://a.invalid", 1, t0, false),
		documentFact("doc-1", "", 2, t0, true),
	}, "scope-1", "gen-2", DeltaDocuments{})
	if len(write.Documents) != 0 || len(write.Deletions) != 1 || write.Deletions[0].UID != DocumentUID("doc-1") {
		t.Fatalf("documents = %+v deletions = %+v", write.Documents, write.Deletions)
	}
	if write.Sweep == nil || len(write.Sweep.Keep) != 0 {
		t.Fatalf("sweep = %+v, want a sweep that keeps nothing", write.Sweep)
	}
}

func TestBuildWriteDeltaDeletesChangedDocumentsWithoutAFactAndNeverSweeps(t *testing.T) {
	write, _ := BuildWrite([]facts.Envelope{
		documentFact("doc:git:repo-1:README.md", "", 1, t0, false),
	}, "scope-1", "gen-2", DeltaDocuments{Delta: true, DocumentIDs: []string{
		"doc:git:repo-1:README.md", "doc:git:repo-1:gone.md",
	}})
	if write.Sweep != nil {
		t.Fatalf("delta generation swept: %+v", write.Sweep)
	}
	if len(write.Deletions) != 1 || write.Deletions[0].UID != DocumentUID("doc:git:repo-1:gone.md") {
		t.Fatalf("deletions = %+v", write.Deletions)
	}
	if write.Deletions[0].Fence != (Fence{GenerationID: "gen-2", Token: 1, ObservedAt: t0}) {
		t.Fatalf("delta deletion fence = %+v, want the generation's winning fence", write.Deletions[0].Fence)
	}
}

func TestBuildWriteWithoutDocumentFactsHasNoSweepFence(t *testing.T) {
	write, _ := BuildWrite(nil, "scope-1", "gen-2", DeltaDocuments{})
	if write.Sweep != nil || len(write.Deletions) != 0 {
		t.Fatalf("empty generation wrote %+v", write)
	}
}

func TestBuildWriteCountsUndecodableDocuments(t *testing.T) {
	bad := documentFact("", "", 1, t0, false)
	delete(bad.Payload, "document_id")
	_, stats := BuildWrite([]facts.Envelope{bad}, "scope-1", "gen-2", DeltaDocuments{})
	if stats.UndecodableSkipped != 1 {
		t.Fatalf("undecodable = %d, want 1", stats.UndecodableSkipped)
	}
}

func TestLinkEdgeRowsResolveOnlyRepositoryLinks(t *testing.T) {
	rows, quarantined, err := LinkEdgeRows([]facts.Envelope{
		linkFact("doc-1", "s1", "l1", "https://github.com/Acme/API/blob/main/README.md", "repository"),
		linkFact("doc-1", "s1", "l2", "jira://OPS-12", "work_item"),
		linkFact("doc-1", "s1", "l4", "https://example.invalid/page", "external_uri"),
		linkFact("doc-1", "", "l5", "https://github.com/acme/web", "repository"),
		linkFact("doc-1", "s1", "l7", "https://github.com/acme", "repository"),
		linkFact("doc-1", "s1", "l8", "ssh://github.com/acme/api", "repository"),
	}, "scope-1")
	if err != nil || len(quarantined) != 0 {
		t.Fatalf("err = %v quarantined = %v", err, quarantined)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %#v, want exactly the in-section two-segment repository link", rows)
	}
	repo := rows[0]
	if repo["target_kind"] != TargetKindRepositoryRemoteURL || repo["target_entity_id"] != "https://github.com/acme/api" {
		t.Fatalf("repository row = %#v", repo)
	}
	if repo["section_uid"] != SectionUID("doc-1", "s1") || repo["scope_id"] != "scope-1" || repo["link_id"] != "l1" {
		t.Fatalf("row identity = %#v", repo)
	}
}

func TestLinkEdgeRowsDeduplicateOneTargetPerSection(t *testing.T) {
	rows, _, _ := LinkEdgeRows([]facts.Envelope{
		linkFact("doc-1", "s1", "l1", "https://github.com/acme/api", "repository"),
		linkFact("doc-1", "s1", "l2", "https://github.com/acme/api/issues", "repository"),
		linkFact("doc-1", "s2", "l3", "https://github.com/acme/api", "repository"),
	}, "scope-1")
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want one edge per section and repository", len(rows))
	}
}

func TestLinkEdgeRowsQuarantineMalformedLinks(t *testing.T) {
	bad := linkFact("doc-1", "s1", "l1", "https://github.com/acme/api", "repository")
	delete(bad.Payload, "link_id")
	rows, quarantined, err := LinkEdgeRows([]facts.Envelope{bad}, "scope-1")
	if err != nil || len(rows) != 0 || len(quarantined) != 1 {
		t.Fatalf("rows = %d quarantined = %d err = %v", len(rows), len(quarantined), err)
	}
}

// A delta that only deletes a document carries no documentation_document
// fact; the deletion still needs a fence, taken from the generation's other
// facts.
func TestBuildWriteDeletedOnlyDeltaFencesFromTheGenerationsOtherFacts(t *testing.T) {
	repoFact := facts.Envelope{FactKind: "repository", GenerationID: "gen-2", FencingToken: 1, ObservedAt: t0}
	write, _ := BuildWrite([]facts.Envelope{repoFact}, "scope-1", "gen-2", DeltaDocuments{
		Delta: true, DocumentIDs: []string{"doc:git:repo-1:gone.md"},
	})
	if len(write.Deletions) != 1 || write.Deletions[0].Fence != (Fence{GenerationID: "gen-2", Token: 1, ObservedAt: t0}) {
		t.Fatalf("deletions = %+v", write.Deletions)
	}
}

// A complete generation that no longer carries any document sweeps them all.
func TestBuildWriteCompleteGenerationWithoutDocumentsSweepsEverything(t *testing.T) {
	repoFact := facts.Envelope{FactKind: "repository", GenerationID: "gen-2", FencingToken: 1, ObservedAt: t0}
	write, _ := BuildWrite([]facts.Envelope{repoFact}, "scope-1", "gen-2", DeltaDocuments{})
	if write.Sweep == nil || len(write.Sweep.Keep) != 0 {
		t.Fatalf("sweep = %+v, want a sweep keeping nothing", write.Sweep)
	}
}
