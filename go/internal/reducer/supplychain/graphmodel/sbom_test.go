// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

const (
	testScope = "scope-a"
	testGen   = "gen-1"
)

var (
	digestA = "sha256:" + strings.Repeat("a", 64)
	digestB = "sha256:" + strings.Repeat("b", 64)
	t0      = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
)

func ownFact(kind, factID string, token int64, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: factID, FactKind: kind, ScopeID: testScope, GenerationID: testGen,
		FencingToken: token, ObservedAt: t0, Payload: payload,
	}
}

func sbomDoc(id string, token int64) facts.Envelope {
	return ownFact(chain.SBOMDocumentFactKind, "fact-"+id, token, map[string]any{
		"document_id": id, "format": "cyclonedx", "spec_version": "1.6",
	})
}

func sbomComponent(factID, documentID, packageID, version string) facts.Envelope {
	return ownFact(chain.SBOMComponentFactKind, factID, 1, map[string]any{
		"document_id": documentID, "component_id": factID, "package_id": packageID, "version": version,
	})
}

func attached(documentID, digest string) SBOMAttachment {
	return SBOMAttachment{
		DocumentID: documentID, ArtifactKind: ArtifactKindSBOM, SubjectDigest: digest,
		Attached: true, Status: "attached_verified", Format: "cyclonedx",
	}
}

func TestBuildSBOMGraphPositiveExactEdges(t *testing.T) {
	write, stats := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{
			sbomDoc("doc-1", 1),
			sbomComponent("c1", "doc-1", "pkg:npm/left-pad", "1.3.0"),
			sbomComponent("c2", "doc-1", "pkg:npm/left-pad", "1.3.0"),
			sbomComponent("c3", "doc-1", "pkg:npm/nover", ""),
		},
		Attachments: []SBOMAttachment{attached("doc-1", digestA)},
	})
	if len(write.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(write.Nodes))
	}
	node := write.Nodes[0]
	want := []Edge{
		{Type: RelContainsComponent, TargetLabel: AnchorPackage, TargetKey: "pkg:npm/left-pad", ViaDigest: digestA},
		{Type: RelContainsComponent, TargetLabel: AnchorPackage, TargetKey: "pkg:npm/nover", ViaDigest: digestA},
		{Type: RelContainsComponent, TargetLabel: AnchorPackageVersion, TargetKey: "pkg:npm/left-pad", TargetVersion: "1.3.0", ViaDigest: digestA},
		{Type: RelHasSBOM, TargetLabel: AnchorContainerImage, TargetKey: digestA},
	}
	got := append([]Edge(nil), node.Edges...)
	sortEdges(got)
	sortEdges(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("edges = %#v\nwant %#v", got, want)
	}
	if !node.ComponentsComplete || node.Label != LabelSBOMDocument || node.Properties["subject_digest"] != digestA {
		t.Fatalf("node = %#v", node)
	}
	if stats.Edges != 4 || stats.AmbiguousSkipped != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestBuildSBOMGraphAttestationEdge(t *testing.T) {
	stmt := ownFact(chain.AttestationStatementFactKind, "fact-st", 1, map[string]any{
		"statement_id": "st-1", "subject_digests": []any{digestA}, "predicate_type": "https://slsa.dev/provenance/v1",
	})
	a := attached("st-1", digestA)
	a.ArtifactKind, a.PredicateType = ArtifactKindAttestation, "https://slsa.dev/provenance/v1"
	write, _ := BuildSBOMAttestationGraph(SBOMInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{stmt}, Attachments: []SBOMAttachment{a}})
	if len(write.Nodes) != 1 || write.Nodes[0].Label != LabelAttestation {
		t.Fatalf("nodes = %#v", write.Nodes)
	}
	want := []Edge{{Type: RelHasAttestation, TargetLabel: AnchorContainerImage, TargetKey: digestA}}
	if !reflect.DeepEqual(write.Nodes[0].Edges, want) || write.Nodes[0].ComponentsComplete {
		t.Fatalf("node = %#v", write.Nodes[0])
	}
	if write.Nodes[0].Properties["predicate_type"] != "https://slsa.dev/provenance/v1" {
		t.Fatalf("props = %#v", write.Nodes[0].Properties)
	}
}

func TestBuildSBOMGraphFailsClosed(t *testing.T) {
	cases := map[string][]SBOMAttachment{
		"tag digest":       {attached("doc-1", "sha256:abc")},
		"host subject":     {func() SBOMAttachment { a := attached("doc-1", digestA); a.SubjectKind = "host"; return a }()},
		"not attached":     {func() SBOMAttachment { a := attached("doc-1", digestA); a.Attached = false; return a }()},
		"no decision":      nil,
		"uppercase digest": {attached("doc-1", "sha256:"+strings.Repeat("A", 64))},
	}
	for name, decided := range cases {
		t.Run(name, func(t *testing.T) {
			write, stats := BuildSBOMAttestationGraph(SBOMInput{
				ScopeID: testScope, GenerationID: testGen,
				Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), sbomComponent("c1", "doc-1", "pkg:npm/x", "1")},
				Attachments: decided,
			})
			if len(write.Nodes) != 1 || len(write.Nodes[0].Edges) != 0 || stats.Edges != 0 {
				t.Fatalf("want node with no edges, got %#v", write.Nodes)
			}
			// Still complete: an unattached document retracts any stale edges.
			if !write.Nodes[0].ComponentsComplete {
				t.Fatal("unattached document must stay retractable")
			}
		})
	}
}

func TestBuildSBOMGraphAmbiguousDigestsOwnNoEdge(t *testing.T) {
	write, stats := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), sbomComponent("c1", "doc-1", "pkg:npm/x", "1")},
		Attachments: []SBOMAttachment{attached("doc-1", digestA), attached("doc-1", digestB)},
	})
	if len(write.Nodes[0].Edges) != 0 || stats.AmbiguousSkipped != 1 {
		t.Fatalf("node = %#v stats = %#v", write.Nodes[0], stats)
	}
	if write.Nodes[0].Properties["subject_digest"] != nil {
		t.Fatalf("ambiguous subject must not be stored: %#v", write.Nodes[0].Properties)
	}
}

func TestBuildSBOMGraphTombstoneAndScope(t *testing.T) {
	live := sbomDoc("doc-1", 1)
	tomb := sbomDoc("doc-1", 1)
	tomb.IsTombstone = true
	other := sbomDoc("doc-x", 1)
	other.ScopeID = "scope-other"
	write, _ := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{live, tomb, other},
		Attachments: []SBOMAttachment{attached("doc-1", digestA), attached("doc-x", digestA)},
	})
	if len(write.Nodes) != 0 {
		t.Fatalf("nodes = %#v", write.Nodes)
	}
	want := []Deletion{{Label: LabelSBOMDocument, ID: "doc-1", Fence: Fence{GenerationID: testGen, Token: 1, ObservedAt: t0}}}
	if !reflect.DeepEqual(write.Deletions, want) {
		t.Fatalf("deletions = %#v", write.Deletions)
	}

	newer := sbomDoc("doc-1", 2)
	write, _ = BuildSBOMAttestationGraph(SBOMInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{tomb, newer}})
	if len(write.Deletions) != 0 || len(write.Nodes) != 1 {
		t.Fatalf("newer live fact must win: %#v", write)
	}
}

func TestBuildSBOMGraphUndecodableComponentBlocksRetraction(t *testing.T) {
	bad := ownFact(chain.SBOMComponentFactKind, "c-bad", 1, map[string]any{"document_id": "doc-1", "package_id": 42})
	write, stats := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), sbomDoc("doc-2", 1), bad},
		Attachments: []SBOMAttachment{attached("doc-1", digestA), attached("doc-2", digestA)},
	})
	if stats.UndecodableSkipped != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	byID := map[string]Node{}
	for _, n := range write.Nodes {
		byID[n.ID] = n
	}
	if byID["doc-1"].ComponentsComplete || !byID["doc-2"].ComponentsComplete {
		t.Fatalf("completeness = %v %v", byID["doc-1"].ComponentsComplete, byID["doc-2"].ComponentsComplete)
	}

	orphan := ownFact(chain.SBOMComponentFactKind, "c-orphan", 1, map[string]any{"package_id": "x"})
	write, _ = BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{sbomDoc("doc-2", 1), orphan},
	})
	if write.Nodes[0].ComponentsComplete {
		t.Fatal("a component with no document must block every retraction")
	}
}

func sortEdges(edges []Edge) {
	for i := 1; i < len(edges); i++ {
		for j := i; j > 0 && edgeLess(edges[j], edges[j-1]); j-- {
			edges[j], edges[j-1] = edges[j-1], edges[j]
		}
	}
}

// TestBuildSBOMGraphPURLOnlyComponentFallsBackToCanonicalPackageID proves a
// scanner-produced sbom.component that carries only a purl still owns its
// CONTAINS_COMPONENT edges: the package id is the canonical packageidentity
// id the Package anchor's uid is keyed by, and the version falls back to the
// purl version. A malformed purl derives no id and is counted, never guessed.
func TestBuildSBOMGraphPURLOnlyComponentFallsBackToCanonicalPackageID(t *testing.T) {
	purlOnly := func(factID, purl string) facts.Envelope {
		return ownFact(chain.SBOMComponentFactKind, factID, 1, map[string]any{
			"document_id": "doc-1", "component_id": factID, "purl": purl,
		})
	}
	write, stats := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{
			sbomDoc("doc-1", 1),
			purlOnly("c1", "pkg:npm/lodash@4.17.21"),
			purlOnly("c2", "pkg:npm"),
			purlOnly("c3", "not-a-purl"),
		},
		Attachments: []SBOMAttachment{attached("doc-1", digestA)},
	})
	if len(write.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(write.Nodes))
	}
	const lodash = "npm://registry.npmjs.org/lodash"
	want := []Edge{
		{Type: RelContainsComponent, TargetLabel: AnchorPackage, TargetKey: lodash, ViaDigest: digestA},
		{Type: RelContainsComponent, TargetLabel: AnchorPackageVersion, TargetKey: lodash, TargetVersion: "4.17.21", ViaDigest: digestA},
		{Type: RelHasSBOM, TargetLabel: AnchorContainerImage, TargetKey: digestA},
	}
	got := append([]Edge(nil), write.Nodes[0].Edges...)
	sortEdges(got)
	sortEdges(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("edges = %#v\nwant %#v", got, want)
	}
	if stats.UnresolvedSkipped != 2 {
		t.Fatalf("unresolved = %d, want the two malformed purls counted", stats.UnresolvedSkipped)
	}
	if !write.Nodes[0].ComponentsComplete {
		t.Fatal("a decoded component without an anchor identity must not block retraction")
	}
}

// TestPURLVersion proves purlVersion reads the version segment of a purl
// only, so a non-purl string carrying '@' never yields a version.
func TestPURLVersion(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"pkg:npm/lodash@4.17.21", "4.17.21"},
		{"pkg:npm/%40scope/pkg@1.2.3?arch=x86#sub/path", "1.2.3"},
		{"pkg:npm/lodash", ""},
		{"user@host", ""},
		{"lodash@4.17.21", ""},
		{"", ""},
	} {
		if got := purlVersion(tc.in); got != tc.want {
			t.Errorf("purlVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
