// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

type stubFactKindLister struct {
	scopeID      string
	generationID string
	factKinds    []string
	envelopes    []facts.Envelope
	err          error
}

func (s *stubFactKindLister) ListFactsByKind(_ context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	s.scopeID = scopeID
	s.generationID = generationID
	s.factKinds = append([]string(nil), factKinds...)
	return s.envelopes, s.err
}

func TestTaintEvidenceLoaderForwardsTaintKind(t *testing.T) {
	t.Parallel()

	want := []facts.Envelope{{FactID: "f-taint", FactKind: code.TaintEvidenceFactKind}}
	stub := &stubFactKindLister{envelopes: want}
	got, err := NewTaintEvidenceLoader(stub).LoadCodeTaintEvidence(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCodeTaintEvidence() error = %v", err)
	}
	if stub.scopeID != "scope-1" || stub.generationID != "gen-1" || !slices.Equal(stub.factKinds, []string{code.TaintEvidenceFactKind}) {
		t.Fatalf("forwarded (%q, %q, %v), want (scope-1, gen-1, [%s])", stub.scopeID, stub.generationID, stub.factKinds, code.TaintEvidenceFactKind)
	}
	if len(got) != 1 || got[0].FactID != "f-taint" {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}

func TestInterprocEvidenceLoaderForwardsInterprocKind(t *testing.T) {
	t.Parallel()

	want := []facts.Envelope{{FactID: "f-interproc", FactKind: code.InterprocEvidenceFactKind}}
	stub := &stubFactKindLister{envelopes: want}
	got, err := NewInterprocEvidenceLoader(stub).LoadCodeInterprocEvidenceFacts(context.Background(), "scope-2", "gen-2")
	if err != nil {
		t.Fatalf("LoadCodeInterprocEvidenceFacts() error = %v", err)
	}
	if stub.scopeID != "scope-2" || stub.generationID != "gen-2" || !slices.Equal(stub.factKinds, []string{code.InterprocEvidenceFactKind}) {
		t.Fatalf("forwarded (%q, %q, %v), want (scope-2, gen-2, [%s])", stub.scopeID, stub.generationID, stub.factKinds, code.InterprocEvidenceFactKind)
	}
	if len(got) != 1 || got[0].FactID != "f-interproc" {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}

func TestValueFlowEvidenceLoadersRejectNilLister(t *testing.T) {
	t.Parallel()

	if _, err := NewTaintEvidenceLoader(nil).LoadCodeTaintEvidence(context.Background(), "s", "g"); err == nil {
		t.Fatal("TaintEvidenceLoader(nil) error = nil, want error")
	}
	if _, err := NewInterprocEvidenceLoader(nil).LoadCodeInterprocEvidenceFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("InterprocEvidenceLoader(nil) error = nil, want error")
	}
}
