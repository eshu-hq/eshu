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

func TestRepositoryRemoteURLPreservesGitLabSubgroupsAndStripsWebUISubpaths(t *testing.T) {
	cases := []struct {
		name string
		uri  string
		want string
	}{
		{
			name: "gitlab subgroup bare repo",
			uri:  "https://gitlab.example.com/group/subgroup/repo",
			want: "https://gitlab.example.com/group/subgroup/repo",
		},
		{
			name: "gitlab subgroup blob url",
			uri:  "https://gitlab.example.com/group/subgroup/repo/-/blob/main/README.md",
			want: "https://gitlab.example.com/group/subgroup/repo",
		},
		{
			name: "gitlab nested subgroups merge request",
			uri:  "https://gitlab.example.com/org/team/subteam/service/-/merge_requests/42",
			want: "https://gitlab.example.com/org/team/subteam/service",
		},
		{
			name: "gitlab group-level issue page is not a repository",
			uri:  "https://gitlab.example.com/group/-/issues/1",
			want: "",
		},
		{
			name: "github blob url",
			uri:  "https://github.com/org/repo/blob/main/doc.md",
			want: "https://github.com/org/repo",
		},
		{
			name: "github repo named wiki preserved",
			uri:  "https://github.com/actions/wiki",
			want: "https://github.com/actions/wiki",
		},
		{
			name: "bitbucket src url",
			uri:  "https://bitbucket.org/workspace/repo/src/main/README.md",
			want: "https://bitbucket.org/workspace/repo",
		},
		{
			name: "gitlab subgroup bare repo named blob",
			uri:  "https://gitlab.com/group/subgroup/blob",
			want: "https://gitlab.com/group/subgroup/blob",
		},
		{
			name: "gitlab subgroup bare repo named tree",
			uri:  "https://gitlab.com/group/subgroup/tree",
			want: "https://gitlab.com/group/subgroup/tree",
		},
		{
			name: "gitlab subgroup bare repo named issues",
			uri:  "https://gitlab.com/group/subgroup/issues",
			want: "https://gitlab.com/group/subgroup/issues",
		},
		{
			name: "gitlab subgroup bare repo named src",
			uri:  "https://gitlab.com/group/subgroup/src",
			want: "https://gitlab.com/group/subgroup/src",
		},
		{
			name: "gitlab subgroup repo named blob with web-ui separator",
			uri:  "https://gitlab.com/group/subgroup/blob/-/blob/main/README.md",
			want: "https://gitlab.com/group/subgroup/blob",
		},
		{
			name: "github settings page normalized to owner/repo",
			uri:  "https://github.com/org/repo/settings",
			want: "https://github.com/org/repo",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repositoryRemoteURL(tc.uri); got != tc.want {
				t.Fatalf("repositoryRemoteURL(%q) = %q, want %q", tc.uri, got, tc.want)
			}
		})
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

func TestBuildWriteExtractsReferencedWorkItemKeys(t *testing.T) {
	metaLink := linkFact("doc-1", "", "l-meta", "https://jira.invalid/custom", "work_item")
	metaLink.Payload["source_metadata"] = map[string]any{"work_item_key": "eng_core-7"}
	tombstoneLink := linkFact("doc-1", "s1", "l-dead", "jira://DEAD-99", "work_item")
	tombstoneLink.IsTombstone = true

	write, _ := BuildWrite([]facts.Envelope{
		documentFact("doc-1", "https://wiki.invalid/1", 1, t0, false),
		documentFact("doc-2", "https://wiki.invalid/2", 1, t0, false),
		linkFact("doc-1", "s1", "l1", "jira://ops-12", "work_item"),
		linkFact("doc-1", "", "l2", "https://acme.atlassian.net/browse/PROJ-42?focused=1", "work_item"),
		linkFact("doc-1", "s2", "l3", "https://acme.atlassian.net/jira/software/projects/PROJ/boards/1?selectedIssue=PROJ-42", "work_item"),
		linkFact("doc-1", "s1", "l4", "https://acme.atlassian.net/browse/not-a-key", "work_item"),
		linkFact("doc-1", "s1", "l5", "https://acme.atlassian.net/browse/IGNORE-1", "external_uri"),
		metaLink,
		tombstoneLink,
	}, "scope-1", "gen-2", DeltaDocuments{})

	if len(write.Documents) != 2 {
		t.Fatalf("documents = %d, want 2", len(write.Documents))
	}
	wantDoc1 := []string{"ENG_CORE-7", "OPS-12", "PROJ-42"}
	if !reflect.DeepEqual(write.Documents[0].ReferencedWorkItemKeys, wantDoc1) {
		t.Fatalf("doc-1 ReferencedWorkItemKeys = %v, want %v", write.Documents[0].ReferencedWorkItemKeys, wantDoc1)
	}
	if !reflect.DeepEqual(write.Documents[0].Properties["referenced_work_item_keys"], wantDoc1) {
		t.Fatalf("doc-1 property referenced_work_item_keys = %#v, want %v", write.Documents[0].Properties["referenced_work_item_keys"], wantDoc1)
	}
	if !reflect.DeepEqual(write.Documents[1].ReferencedWorkItemKeys, []string{}) {
		t.Fatalf("doc-2 ReferencedWorkItemKeys = %#v, want empty slice", write.Documents[1].ReferencedWorkItemKeys)
	}
}
