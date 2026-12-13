// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// TestBuildCICDGraphIdentityFailsClosed covers each identity rule of the run
// and deployment builders: a live fact that fails decode is skipped even
// when its raw payload names an identity, an undecodable tombstone still
// deletes by its raw identity, and a blank provider, run id, or deployment
// id never becomes a node.
func TestBuildCICDGraphIdentityFailsClosed(t *testing.T) {
	undecodableRun := ownFact(facts.CICDRunFactKind, "run-bad", 1, map[string]any{
		"provider": "github_actions", "run_id": "100", "run_attempt": 7,
	})
	tombRun := undecodableRun
	tombRun.FactID, tombRun.IsTombstone = "run-tomb", true
	blankProvider := ciRun("101", "repo-api", 1)
	blankProvider.Payload["provider"] = "  "
	blankRunID := ciRun("102", "repo-api", 1)
	blankRunID.Payload["run_id"] = "  "
	blankDepProvider := ciDeployment("9", "repo-api", "production", 1)
	blankDepProvider.Payload["provider"] = "  "
	blankDepID := ciDeployment("10", "repo-api", "production", 1)
	blankDepID.Payload["deployment_id"] = "  "

	for _, tc := range []struct {
		name          string
		env           facts.Envelope
		nodes, delete int
	}{
		{"undecodable live run", undecodableRun, 0, 0},
		{"undecodable tombstone run", tombRun, 0, 1},
		{"blank run provider", blankProvider, 0, 0},
		{"blank run id", blankRunID, 0, 0},
		{"blank deployment provider", blankDepProvider, 0, 0},
		{"blank deployment id", blankDepID, 0, 0},
		{"complete run", ciRun("103", "repo-api", 1), 1, 0},
		{"complete deployment", ciDeployment("11", "repo-api", "production", 1), 1, 0},
	} {
		write, stats := BuildCICDGraph(CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{tc.env}})
		if len(write.Nodes) != tc.nodes || len(write.Deletions) != tc.delete {
			t.Fatalf("%s: nodes %#v deletions %#v stats %#v", tc.name, write.Nodes, write.Deletions, stats)
		}
		if tc.nodes+tc.delete == 0 && stats.UndecodableSkipped != 1 {
			t.Fatalf("%s: stats = %#v, want one undecodable skip", tc.name, stats)
		}
	}
}

func TestBuildCICDGraphRunAttemptDefaultsOnlyWhenBlank(t *testing.T) {
	second := ciRun("100", "repo-api", 1)
	second.Payload["run_attempt"] = "2"
	blank := ciRun("101", "repo-api", 1)
	delete(blank.Payload, "run_attempt")
	write, _ := BuildCICDGraph(CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{second, blank}})
	byID := nodesByID(write.Nodes)
	if got := byID[RunNodeID("github_actions", "100", "2")].Properties["run_attempt"]; got != "2" {
		t.Fatalf("run_attempt = %#v, want 2", got)
	}
	if got := byID[RunNodeID("github_actions", "101", "")].Properties["run_attempt"]; got != "1" {
		t.Fatalf("blank run_attempt = %#v, want 1", got)
	}
}

func TestBuildSBOMGraphOlderTombstoneNeverDeletesNewerDocument(t *testing.T) {
	older := sbomDoc("doc-1", 1)
	older.IsTombstone = true
	write, _ := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{sbomDoc("doc-1", 2), older},
	})
	if len(write.Deletions) != 0 || len(write.Nodes) != 1 {
		t.Fatalf("an older tombstone must not delete a newer document: %#v", write)
	}
}

// TestBuildSBOMGraphUndecodableDocumentIdentity proves a tombstone that no
// longer decodes deletes by the raw document_id or statement_id it names,
// while a live undecodable fact, or a tombstone naming no id, is skipped.
func TestBuildSBOMGraphUndecodableDocumentIdentity(t *testing.T) {
	broken := func(kind, factID, idKey, id string, tombstone bool) facts.Envelope {
		env := ownFact(kind, factID, 1, map[string]any{idKey: id, "parse_status": 42})
		env.IsTombstone = tombstone
		return env
	}
	for _, tc := range []struct {
		name   string
		env    facts.Envelope
		delete string
		label  string
	}{
		{"tombstone statement", broken(chain.AttestationStatementFactKind, "f1", "statement_id", "st-1", true), "st-1", LabelAttestation},
		{"tombstone document", broken(chain.SBOMDocumentFactKind, "f2", "document_id", "doc-1", true), "doc-1", LabelSBOMDocument},
		{"live statement", broken(chain.AttestationStatementFactKind, "f3", "statement_id", "st-2", false), "", ""},
		{"live document", broken(chain.SBOMDocumentFactKind, "f4", "document_id", "doc-2", false), "", ""},
		{"tombstone statement without id", broken(chain.AttestationStatementFactKind, "f5", "statement_id", " ", true), "", ""},
		{"tombstone document without id", broken(chain.SBOMDocumentFactKind, "f6", "document_id", " ", true), "", ""},
	} {
		write, stats := BuildSBOMAttestationGraph(SBOMInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{tc.env}})
		if len(write.Nodes) != 0 {
			t.Fatalf("%s: an undecodable fact must not become a node: %#v", tc.name, write.Nodes)
		}
		if tc.delete == "" {
			if len(write.Deletions) != 0 || stats.UndecodableSkipped != 1 {
				t.Fatalf("%s: deletions %#v stats %#v", tc.name, write.Deletions, stats)
			}
			continue
		}
		if len(write.Deletions) != 1 || write.Deletions[0].ID != tc.delete || write.Deletions[0].Label != tc.label {
			t.Fatalf("%s: deletions = %#v", tc.name, write.Deletions)
		}
	}
}

func TestBuildSBOMGraphBlankComponentDocumentBlocksEveryRetraction(t *testing.T) {
	blank := ownFact(chain.SBOMComponentFactKind, "c-blank", 1, map[string]any{"document_id": "   ", "component_id": "c", "package_id": "x"})
	write, stats := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), blank},
		Attachments: []SBOMAttachment{attached("doc-1", digestA)},
	})
	if stats.UndecodableSkipped != 1 || write.Nodes[0].ComponentsComplete {
		t.Fatalf("a component with a blank document_id must block retraction: stats %#v node %#v", stats, write.Nodes[0])
	}
}

func TestBuildSBOMGraphUnattachedDocumentKeepsItsDecisionProperties(t *testing.T) {
	mismatch := SBOMAttachment{DocumentID: "doc-1", ArtifactKind: ArtifactKindSBOM, Status: "subject_mismatch", Format: "cyclonedx"}
	later := SBOMAttachment{DocumentID: "doc-1", ArtifactKind: ArtifactKindSBOM, Status: "unknown_subject", Format: "spdx"}
	write, _ := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{sbomDoc("doc-1", 1)}, Attachments: []SBOMAttachment{mismatch, later},
	})
	props := write.Nodes[0].Properties
	if props["attachment_status"] != "subject_mismatch" || props["format"] != "cyclonedx" || len(write.Nodes[0].Edges) != 0 {
		t.Fatalf("an unattached document carries its first decision: %#v", write.Nodes[0])
	}

	write, _ = BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{sbomDoc("doc-1", 1)}, Attachments: []SBOMAttachment{mismatch, attached("doc-1", digestA), later},
	})
	if got := write.Nodes[0].Properties["attachment_status"]; got != "attached_verified" {
		t.Fatalf("an attached decision wins: %#v", got)
	}
}

func TestEdgeLessOrdersEveryField(t *testing.T) {
	base := Edge{Type: "T", TargetLabel: "L", TargetKey: "K", TargetVersion: "V", ViaDigest: "D"}
	if edgeLess(base, base) {
		t.Fatal("an edge is not less than itself")
	}
	for _, bigger := range []Edge{
		{Type: "U", TargetLabel: "L", TargetKey: "K", TargetVersion: "V", ViaDigest: "D"},
		{Type: "T", TargetLabel: "M", TargetKey: "K", TargetVersion: "V", ViaDigest: "D"},
		{Type: "T", TargetLabel: "L", TargetKey: "L", TargetVersion: "V", ViaDigest: "D"},
		{Type: "T", TargetLabel: "L", TargetKey: "K", TargetVersion: "W", ViaDigest: "D"},
		{Type: "T", TargetLabel: "L", TargetKey: "K", TargetVersion: "V", ViaDigest: "E"},
	} {
		if !edgeLess(base, bigger) || edgeLess(bigger, base) {
			t.Fatalf("edgeLess(%+v, %+v) order wrong", base, bigger)
		}
	}
}

// TestProjectorWithoutClockAndDeletionOnlyBuild proves a Projector built as a
// struct literal (no Clock) still projects, and a build carrying only
// deletions reaches the writer.
func TestProjectorWithoutClockAndDeletionOnlyBuild(t *testing.T) {
	writer := &recordingWriter{stats: WriteStats{NodesDeleted: 1}}
	tomb := sbomDoc("doc-1", 1)
	tomb.IsTombstone = true
	got, err := (&Projector{Writer: writer}).ProjectSBOMAttestation(context.Background(), SBOMInput{
		ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{tomb},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0].Deletions) != 1 || got.NodesDeleted != 1 {
		t.Fatalf("a deletion-only build must reach the writer: writes %#v stats %#v", writer.writes, got)
	}
}
