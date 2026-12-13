// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

const testSBOMDocumentDigestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

func crossScopeFact(env facts.Envelope, scopeID, generationID string, token int64, observedAt time.Time) facts.Envelope {
	env.ScopeID, env.GenerationID, env.FencingToken, env.ObservedAt = scopeID, generationID, token, observedAt
	return env
}

func crossScopeIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-b", ScopeID: "scope-b", GenerationID: "gen-b", SourceSystem: "oci_registry",
		Domain: reducercontract.DomainSBOMAttestationAttachment, Cause: "referrer observed",
	}
}

// TestSBOMAttestationAttachmentHandlerProjectsCrossScopeRedecidedDocuments
// reproduces a Scope B oci.image_referrer that contradicts the subject of a
// Scope A sbom.document attached earlier. The handler loads the Scope A
// document cross-scope and records subject_mismatch in Postgres; the graph
// must also re-project that document under Scope A's own (scope, generation)
// fence, with no image edge, so its stale HAS_SBOM and CONTAINS_COMPONENT
// edges retract instead of stranding in Neo4j.
func TestSBOMAttestationAttachmentHandlerProjectsCrossScopeRedecidedDocuments(t *testing.T) {
	t.Parallel()

	observedA := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	docA := crossScopeFact(sbomDocumentFact("fact-doc-a", "doc-a", testSBOMSubjectDigest, testSBOMDocumentDigestA, "parsed", "verified"), "scope-a", "gen-a", 7, observedA)
	componentA := crossScopeFact(sbomComponentFact("fact-component-a", "doc-a", "pkg:npm/left-pad@1.3.0"), "scope-a", "gen-a", 7, observedA)
	referrerB := crossScopeFact(ociImageReferrerFact("fact-referrer-b", testSBOMOtherDigest, testSBOMDocumentDigestA, "application/vnd.cyclonedx+json"), "scope-b", "gen-b", 3, observedA.Add(time.Hour))

	projector := &recordingSBOMGraphProjector{}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{
		FactLoader:     &stubSBOMAttestationAttachmentFactLoader{scopeFacts: []facts.Envelope{referrerB}, active: []facts.Envelope{docA, componentA}},
		Writer:         writer,
		GraphProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), crossScopeIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	decisions := sbomAttachmentDecisionsByDocument(writer.write.Decisions)
	assertSBOMAttachmentDecision(t, decisions["doc-a"], SBOMAttachmentSubjectMismatch, 0)

	var scopeA *graphmodel.SBOMInput
	for i := range projector.inputs {
		in := projector.inputs[i]
		switch {
		case in.ScopeID == "scope-a" && in.GenerationID == "gen-a":
			scopeA = &projector.inputs[i]
		case in.ScopeID == "scope-b" && in.GenerationID == "gen-b":
		default:
			t.Fatalf("graph projection leaked to untouched scope generation %s/%s", in.ScopeID, in.GenerationID)
		}
	}
	if scopeA == nil {
		t.Fatalf("no graph projection under Scope A's fence; inputs = %+v", projector.inputs)
	}
	for _, env := range scopeA.Envelopes {
		if env.ScopeID != "scope-a" || env.GenerationID != "gen-a" {
			t.Fatalf("scope A projection carries foreign fact %s from %s/%s", env.FactID, env.ScopeID, env.GenerationID)
		}
	}

	write, _ := graphmodel.BuildSBOMAttestationGraph(*scopeA)
	if write.ScopeID != "scope-a" || write.GenerationID != "gen-a" {
		t.Fatalf("write fence = %s/%s, want scope-a/gen-a", write.ScopeID, write.GenerationID)
	}
	if len(write.Nodes) != 1 || write.Nodes[0].ID != "doc-a" {
		t.Fatalf("nodes = %+v, want the re-decided Scope A document", write.Nodes)
	}
	node := write.Nodes[0]
	if len(node.Edges) != 0 {
		t.Fatalf("mismatched document keeps edges %+v; its HAS_SBOM and CONTAINS_COMPONENT edges must retract", node.Edges)
	}
	if node.Fence.Token != 7 || !node.Fence.ObservedAt.Equal(observedA) {
		t.Fatalf("node fence = %+v, want Scope A's own fence", node.Fence)
	}
	if node.Properties["attachment_status"] != string(SBOMAttachmentSubjectMismatch) || node.Properties["subject_digest"] != nil {
		t.Fatalf("node properties = %+v", node.Properties)
	}
}

// TestSBOMAttestationAttachmentHandlerCrossScopeAttachedDocumentKeepsOwnComponents
// is the positive pair: a Scope A document a Scope B referrer confirms stays
// attached, projects under Scope A's fence, and owns its HAS_SBOM edge and
// the CONTAINS_COMPONENT edges of Scope A's own components only.
func TestSBOMAttestationAttachmentHandlerCrossScopeAttachedDocumentKeepsOwnComponents(t *testing.T) {
	t.Parallel()

	observedA := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	docA := crossScopeFact(sbomDocumentFact("fact-doc-a", "doc-a", testSBOMSubjectDigest, testSBOMDocumentDigestA, "parsed", "verified"), "scope-a", "gen-a", 7, observedA)
	componentA := crossScopeFact(sbomComponentFact("fact-component-a", "doc-a", "pkg:npm/left-pad@1.3.0"), "scope-a", "gen-a", 7, observedA)
	componentA.Payload["package_id"] = "pkg:npm/left-pad"
	foreignComponent := crossScopeFact(sbomComponentFact("fact-component-c", "doc-a", "pkg:npm/evil@6.6.6"), "scope-c", "gen-c", 9, observedA)
	foreignComponent.Payload["package_id"] = "pkg:npm/evil"
	referrerB := crossScopeFact(ociImageReferrerFact("fact-referrer-b", testSBOMSubjectDigest, testSBOMDocumentDigestA, "application/vnd.cyclonedx+json"), "scope-b", "gen-b", 3, observedA)

	projector := &recordingSBOMGraphProjector{}
	handler := SBOMAttestationAttachmentHandler{
		FactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: []facts.Envelope{referrerB}, active: []facts.Envelope{docA, componentA, foreignComponent},
		},
		Writer:         &recordingSBOMAttestationAttachmentWriter{},
		GraphProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), crossScopeIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	var scopeA *graphmodel.SBOMInput
	for i := range projector.inputs {
		if projector.inputs[i].ScopeID == "scope-c" {
			t.Fatalf("scope C owns no decided document and must not be projected")
		}
		if projector.inputs[i].ScopeID == "scope-a" {
			scopeA = &projector.inputs[i]
		}
	}
	if scopeA == nil {
		t.Fatalf("no Scope A projection; inputs = %+v", projector.inputs)
	}
	write, _ := graphmodel.BuildSBOMAttestationGraph(*scopeA)
	if len(write.Nodes) != 1 {
		t.Fatalf("nodes = %+v", write.Nodes)
	}
	node := write.Nodes[0]
	hasSBOM, components := false, 0
	for _, edge := range node.Edges {
		switch {
		case edge.Type == graphmodel.RelHasSBOM && edge.TargetKey == testSBOMSubjectDigest:
			hasSBOM = true
		case edge.Type == graphmodel.RelContainsComponent && edge.TargetKey == "pkg:npm/left-pad":
			components++
		default:
			t.Fatalf("unexpected edge %+v", edge)
		}
	}
	if !hasSBOM || components == 0 || !node.ComponentsComplete {
		t.Fatalf("edges = %+v complete = %v", node.Edges, node.ComponentsComplete)
	}
}

// TestSBOMGraphInputsOrdersOwnersAndFencesFacts proves sbomGraphInputs puts
// the intent's own generation first, then every other owner sorted by scope
// and then generation, each input carrying only its owner's facts and the
// decisions of the documents it owns; an owner whose document no decision
// names is never projected.
func TestSBOMGraphInputsOrdersOwnersAndFencesFacts(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	doc := func(scope, gen, id string) facts.Envelope {
		return crossScopeFact(sbomDocumentFact("fact-"+id, id, testSBOMSubjectDigest, testSBOMDocumentDigestA, "parsed", "verified"), scope, gen, 1, observed)
	}
	statement := crossScopeFact(attestationStatementFact("fact-st-b", "st-b", testSBOMSubjectDigest, testSBOMDocumentDigestA, "parsed", "verified"), "scope-b", "gen-0", 1, observed)
	own := crossScopeFact(ociImageReferrerFact("fact-own", testSBOMSubjectDigest, testSBOMDocumentDigestA, "application/vnd.cyclonedx+json"), "scope-self", "gen-self", 1, observed)
	envelopes := []facts.Envelope{
		own,
		doc("scope-b", "gen-0", "doc-b0"), statement,
		doc("scope-a", "gen-2", "doc-a2"),
		doc("scope-c", "gen-9", "doc-undecided"),
		doc("scope-a", "gen-1", "doc-a1"),
		doc("scope-self", "gen-other", "doc-self-other"),
	}
	decisions := []SBOMAttestationAttachmentDecision{
		{DocumentID: "doc-a1"}, {DocumentID: "doc-a2"}, {DocumentID: "doc-b0"}, {DocumentID: "st-b"}, {DocumentID: "doc-self-other"},
	}
	inputs := sbomGraphInputs("scope-self", "gen-self", []facts.Envelope{own}, envelopes, decisions)
	type owner struct{ scope, gen string }
	want := []owner{{"scope-self", "gen-self"}, {"scope-a", "gen-1"}, {"scope-a", "gen-2"}, {"scope-b", "gen-0"}, {"scope-self", "gen-other"}}
	wantDocs := [][]string{
		{"doc-a1", "doc-a2", "doc-b0", "st-b", "doc-self-other"}, {"doc-a1"}, {"doc-a2"}, {"doc-b0", "st-b"}, {"doc-self-other"},
	}
	if len(inputs) != len(want) {
		t.Fatalf("inputs = %d, want %d: %+v", len(inputs), len(want), inputs)
	}
	for i, in := range inputs {
		if (owner{in.ScopeID, in.GenerationID}) != want[i] {
			t.Fatalf("input %d owner = %s/%s, want %+v", i, in.ScopeID, in.GenerationID, want[i])
		}
		var docs []string
		for _, a := range in.Attachments {
			docs = append(docs, a.DocumentID)
		}
		if strings.Join(docs, ",") != strings.Join(wantDocs[i], ",") {
			t.Fatalf("input %d attachments = %v, want %v", i, docs, wantDocs[i])
		}
		if i == 0 {
			if len(in.Envelopes) != 1 || in.Envelopes[0].FactID != "fact-own" {
				t.Fatalf("own input envelopes = %+v", in.Envelopes)
			}
			continue
		}
		for _, env := range in.Envelopes {
			if env.ScopeID != in.ScopeID || env.GenerationID != in.GenerationID {
				t.Fatalf("input %d carries foreign fact %s", i, env.FactID)
			}
		}
	}
}
