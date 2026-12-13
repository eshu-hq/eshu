// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

type recordingSBOMGraphProjector struct {
	inputs []graphmodel.SBOMInput
	err    error
}

func (p *recordingSBOMGraphProjector) ProjectSBOMAttestation(_ context.Context, in graphmodel.SBOMInput) (graphmodel.WriteStats, error) {
	p.inputs = append(p.inputs, in)
	return graphmodel.WriteStats{EdgesCreated: 2}, p.err
}

// TestSBOMAttestationAttachmentHandlerProjectsGraph proves the handler hands
// the generation's own facts and one attachment per decision to the graph
// projector, marks only attached statuses as attached, and fails the intent
// when the graph write fails.
func TestSBOMAttestationAttachmentHandlerProjectsGraph(t *testing.T) {
	t.Parallel()

	document := sbomDocumentFact("doc-verified", "doc-verified", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "parsed", "verified")
	projector := &recordingSBOMGraphProjector{}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{
		FactLoader:     &stubSBOMAttestationAttachmentFactLoader{scopeFacts: []facts.Envelope{document}},
		Writer:         writer,
		GraphProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), sbomReadModelIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(projector.inputs) != 1 {
		t.Fatalf("graph projector calls = %d, want 1", len(projector.inputs))
	}
	in := projector.inputs[0]
	if in.ScopeID != sbomReadModelIntent().ScopeID || in.GenerationID != "generation-sbom" || len(in.Envelopes) != 1 {
		t.Fatalf("graph input = %+v", in)
	}
	if len(in.Attachments) != len(writer.write.Decisions) {
		t.Fatalf("attachments = %d, decisions = %d", len(in.Attachments), len(writer.write.Decisions))
	}
	for i, a := range in.Attachments {
		d := writer.write.Decisions[i]
		if a.DocumentID != d.DocumentID || a.SubjectDigest != d.SubjectDigest || a.Attached != isAttachedStatus(d.AttachmentStatus) {
			t.Fatalf("attachment %d = %+v for decision %+v", i, a, d)
		}
	}

	sentinel := errors.New("neo4j down")
	failing := handler
	failing.GraphProjector = &recordingSBOMGraphProjector{err: sentinel}
	if _, err := failing.Handle(context.Background(), sbomReadModelIntent()); !errors.Is(err, sentinel) {
		t.Fatalf("Handle error = %v, want the graph error wrapped", err)
	}
}

func TestSBOMGraphAttachmentsCarryAttestationMetadata(t *testing.T) {
	t.Parallel()

	got := sbomGraphAttachments([]SBOMAttestationAttachmentDecision{
		{
			DocumentID: "st", ArtifactKind: "attestation", AttachmentStatus: SBOMAttachmentAttachedVerified,
			SLSAProvenancePredicateType: "https://slsa.dev/provenance/v1", SLSAProvenanceBuilderID: "builder",
		},
		{DocumentID: "doc", ArtifactKind: "sbom", AttachmentStatus: SBOMAttachmentSubjectMismatch},
	})
	if !got[0].Attached || got[0].PredicateType != "https://slsa.dev/provenance/v1" || got[0].BuilderID != "builder" {
		t.Fatalf("attestation attachment = %+v", got[0])
	}
	if got[1].Attached || got[1].Status != string(SBOMAttachmentSubjectMismatch) {
		t.Fatalf("mismatch attachment = %+v", got[1])
	}
}
