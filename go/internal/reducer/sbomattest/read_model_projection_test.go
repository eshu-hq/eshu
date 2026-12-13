// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
)

type recordingSBOMComponentProjector struct {
	requests []supplyreadmodel.SBOMRequest
	err      error
}

func (p *recordingSBOMComponentProjector) ProjectSBOMComponents(_ context.Context, req supplyreadmodel.SBOMRequest) (supplyreadmodel.Result, error) {
	p.requests = append(p.requests, req)
	return supplyreadmodel.Result{}, p.err
}

func sbomReadModelIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-sbom-read-model", ScopeID: "sbom://oci/" + testSBOMSubjectDigest, GenerationID: "generation-sbom",
		SourceSystem: "sbom_attestation", Domain: reducercontract.DomainSBOMAttestationAttachment, Cause: "sbom attachment observed",
	}
}

// TestSBOMAttestationAttachmentHandlerProjectsComponents proves the handler
// hands the generation's own facts and each attached document's subject
// context to the component read model projector, and fails the intent when
// the projection fails.
func TestSBOMAttestationAttachmentHandlerProjectsComponents(t *testing.T) {
	t.Parallel()

	document := sbomDocumentFact("doc-verified", "doc-verified", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "parsed", "verified")
	component := facts.Envelope{
		FactID: "component-1", FactKind: chain.SBOMComponentFactKind,
		Payload: map[string]any{"document_id": "doc-verified", "component_id": "pkg-1", "purl": "pkg:npm/left-pad@1.3.0"},
	}
	projector := &recordingSBOMComponentProjector{}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{
		FactLoader:         &stubSBOMAttestationAttachmentFactLoader{scopeFacts: []facts.Envelope{document, component}},
		Writer:             writer,
		ComponentProjector: projector,
	}
	if _, err := handler.Handle(context.Background(), sbomReadModelIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(projector.requests) != 1 {
		t.Fatalf("projector calls = %d, want 1", len(projector.requests))
	}
	req := projector.requests[0]
	if req.ScopeID != sbomReadModelIntent().ScopeID || req.GenerationID != "generation-sbom" || len(req.Envelopes) != 2 {
		t.Fatalf("projector request = %+v, want the intent scope generation and both loaded facts", req)
	}
	var decision SBOMAttestationAttachmentDecision
	for _, d := range writer.write.Decisions {
		if d.DocumentID == "doc-verified" {
			decision = d
		}
	}
	got, ok := req.Documents["doc-verified"]
	if isAttachedStatus(decision.AttachmentStatus) {
		if !ok || got.SubjectDigest != testSBOMSubjectDigest {
			t.Fatalf("document context = %+v (status %s), want the attached subject digest", got, decision.AttachmentStatus)
		}
	} else if ok && got.SubjectDigest != "" {
		t.Fatalf("document context = %+v for unattached status %s, want no subject digest", got, decision.AttachmentStatus)
	}

	sentinelErr := errors.New("store down")
	failing := handler
	failing.ComponentProjector = &recordingSBOMComponentProjector{err: sentinelErr}
	if _, err := failing.Handle(context.Background(), sbomReadModelIntent()); !errors.Is(err, sentinelErr) {
		t.Fatalf("Handle() error = %v, want %v wrapped", err, sentinelErr)
	}
}

func TestSBOMDocumentContextsUseOnlyAttachedDecisions(t *testing.T) {
	t.Parallel()

	contexts := sbomDocumentContexts([]SBOMAttestationAttachmentDecision{
		{DocumentID: "attached", SubjectDigest: "sha256:a", AttachmentStatus: SBOMAttachmentAttachedParseOnly, RepositoryIDs: []string{"repository:r_1"}},
		{DocumentID: "mismatch", SubjectDigest: "sha256:b", AttachmentStatus: SBOMAttachmentSubjectMismatch, RepositoryIDs: []string{"repository:r_2"}},
	})
	if contexts["attached"].SubjectDigest != "sha256:a" || len(contexts["attached"].RepositoryIDs) != 1 {
		t.Fatalf("attached context = %+v", contexts["attached"])
	}
	if _, ok := contexts["mismatch"]; ok {
		t.Fatalf("subject_mismatch document got a context: %+v", contexts["mismatch"])
	}
}
