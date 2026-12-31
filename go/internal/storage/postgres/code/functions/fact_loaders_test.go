// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package functions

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

func TestSourceFactLoaderForwardsFunctionSourceKind(t *testing.T) {
	t.Parallel()

	want := []facts.Envelope{{FactID: "f-src", FactKind: code.FunctionSourceFactKind}}
	stub := &stubFactKindLister{envelopes: want}
	got, err := NewSourceFactLoader(stub).LoadCodeFunctionSourceFacts(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCodeFunctionSourceFacts() error = %v", err)
	}
	if stub.scopeID != "scope-1" || stub.generationID != "gen-1" || !slices.Equal(stub.factKinds, []string{code.FunctionSourceFactKind}) {
		t.Fatalf("forwarded (%q, %q, %v), want (scope-1, gen-1, [%s])", stub.scopeID, stub.generationID, stub.factKinds, code.FunctionSourceFactKind)
	}
	if len(got) != 1 || got[0].FactID != "f-src" {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}

func TestSummaryFactLoaderForwardsSummaryAndGraphIDKinds(t *testing.T) {
	t.Parallel()

	want := []facts.Envelope{{FactID: "f-sum", FactKind: code.FunctionSummaryFactKind}}
	stub := &stubFactKindLister{envelopes: want}
	loader := NewSummaryFactLoader(stub)

	gotSummaries, err := loader.LoadCodeFunctionSummaryFacts(context.Background(), "scope-a", "gen-a")
	if err != nil {
		t.Fatalf("LoadCodeFunctionSummaryFacts() error = %v", err)
	}
	if stub.scopeID != "scope-a" || stub.generationID != "gen-a" || !slices.Equal(stub.factKinds, []string{code.FunctionSummaryFactKind}) {
		t.Fatalf("summary forwarded (%q, %q, %v)", stub.scopeID, stub.generationID, stub.factKinds)
	}
	if len(gotSummaries) != 1 || gotSummaries[0].FactID != "f-sum" {
		t.Fatalf("gotSummaries = %+v, want %+v", gotSummaries, want)
	}

	gotGraphIDs, err := loader.LoadCodeFunctionGraphIDFacts(context.Background(), "scope-b", "gen-b")
	if err != nil {
		t.Fatalf("LoadCodeFunctionGraphIDFacts() error = %v", err)
	}
	if stub.scopeID != "scope-b" || stub.generationID != "gen-b" || !slices.Equal(stub.factKinds, []string{code.FunctionSummaryFactKind}) {
		t.Fatalf("graphID forwarded (%q, %q, %v)", stub.scopeID, stub.generationID, stub.factKinds)
	}
	if len(gotGraphIDs) != 1 || gotGraphIDs[0].FactID != "f-sum" {
		t.Fatalf("gotGraphIDs = %+v, want %+v", gotGraphIDs, want)
	}
}

func TestFunctionFactLoadersRejectNilLister(t *testing.T) {
	t.Parallel()

	if _, err := NewSourceFactLoader(nil).LoadCodeFunctionSourceFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("SourceFactLoader(nil) error = nil, want error")
	}
	if _, err := NewSummaryFactLoader(nil).LoadCodeFunctionSummaryFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("SummaryFactLoader(nil).LoadCodeFunctionSummaryFacts error = nil, want error")
	}
	if _, err := NewSummaryFactLoader(nil).LoadCodeFunctionGraphIDFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("SummaryFactLoader(nil).LoadCodeFunctionGraphIDFacts error = nil, want error")
	}
}
