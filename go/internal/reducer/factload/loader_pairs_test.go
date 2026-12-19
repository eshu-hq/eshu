// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// pairLoader implements the batched scope-generation extension and records
// every entry point, so a test can prove the helper took the fast path and
// never fell back to a per-pair or whole-generation read.
type pairLoader struct {
	result []facts.Envelope
	err    error

	calls     int
	gotPairs  []ScopeGenerationPair
	gotKind   string
	sawAll    bool
	sawByKind bool
}

func (p *pairLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	p.sawAll = true
	return nil, nil
}

func (p *pairLoader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	p.sawByKind = true
	return nil, nil
}

func (p *pairLoader) ListFactsByKindForScopeGenerations(
	_ context.Context,
	pairs []ScopeGenerationPair,
	factKind string,
) ([]facts.Envelope, error) {
	p.calls++
	p.gotPairs = pairs
	p.gotKind = factKind
	if p.err != nil {
		return nil, p.err
	}
	return p.result, nil
}

// perPairKindLoader implements only the kind extension, returning a distinct
// slice per (scope, generation) so the fallback's per-pair order is
// observable. It does not implement the batched extension.
type perPairKindLoader struct {
	byPair map[string][]facts.Envelope
	errOn  string
	err    error

	calls []string
	kinds [][]string
}

func pairKey(scopeID, generationID string) string {
	return scopeID + "|" + generationID
}

func (p *perPairKindLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, errors.New("fallback must use the kind extension when implemented")
}

func (p *perPairKindLoader) ListFactsByKind(
	_ context.Context,
	scopeID string,
	generationID string,
	factKinds []string,
) ([]facts.Envelope, error) {
	key := pairKey(scopeID, generationID)
	p.calls = append(p.calls, key)
	p.kinds = append(p.kinds, append([]string(nil), factKinds...))
	if key == p.errOn {
		return nil, p.err
	}
	return p.byPair[key], nil
}

// countingPlainLoader implements only the base port and counts whole
// generation reads, proving the fallback reaches ListFacts once per pair.
type countingPlainLoader struct {
	calls int
}

func (c *countingPlainLoader) ListFacts(_ context.Context, scopeID, generationID string) ([]facts.Envelope, error) {
	c.calls++
	return []facts.Envelope{{FactID: pairKey(scopeID, generationID)}}, nil
}

func factIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

var testPairs = []ScopeGenerationPair{
	{ScopeID: "scope-a", GenerationID: "gen-a"},
	{ScopeID: "scope-b", GenerationID: ""},
	{ScopeID: "scope-c", GenerationID: "gen-c"},
}

// TestLoadFactsByKindForScopeGenerationsUsesBatchedLoader pins the fast
// path: one batched call with the exact pairs and the trimmed kind, and no
// fallback read of any shape.
func TestLoadFactsByKindForScopeGenerationsUsesBatchedLoader(t *testing.T) {
	t.Parallel()

	l := &pairLoader{result: []facts.Envelope{{FactID: "a1"}, {FactID: "c1"}}}
	got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, testPairs, "  scanner_worker.analysis  ")
	if err != nil {
		t.Fatalf("LoadFactsByKindForScopeGenerations returned %v", err)
	}
	if l.calls != 1 {
		t.Fatalf("batched calls = %d, want 1", l.calls)
	}
	if l.sawAll || l.sawByKind {
		t.Error("batched loader was also asked through a fallback entry point")
	}
	if l.gotKind != "scanner_worker.analysis" {
		t.Errorf("factKind = %q, want trimmed %q", l.gotKind, "scanner_worker.analysis")
	}
	if len(l.gotPairs) != len(testPairs) {
		t.Fatalf("pairs = %v, want %v", l.gotPairs, testPairs)
	}
	for i := range testPairs {
		if l.gotPairs[i] != testPairs[i] {
			t.Errorf("pairs[%d] = %+v, want %+v", i, l.gotPairs[i], testPairs[i])
		}
	}
	if !equalStrings(factIDs(got), []string{"a1", "c1"}) {
		t.Errorf("got %v, want the batched result in order", factIDs(got))
	}
}

// TestLoadFactsByKindForScopeGenerationsClassifiesBatchedErrors pins that a
// fast-path failure passes through ClassifyFactLoadError: transport errors
// become retryable and every error keeps its cause for errors.Is.
func TestLoadFactsByKindForScopeGenerationsClassifiesBatchedErrors(t *testing.T) {
	t.Parallel()

	transport := fmt.Errorf("reading batch: %w", io.ErrUnexpectedEOF)
	permanent := errors.New("column missing")
	for _, tc := range []struct {
		name          string
		err           error
		wantRetryable bool
	}{
		{name: "transport", err: transport, wantRetryable: true},
		{name: "permanent", err: permanent, wantRetryable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			l := &pairLoader{err: tc.err}
			got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, testPairs, "scanner_worker.analysis")
			if got != nil {
				t.Errorf("got %v, want nil on error", got)
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("errors.Is(%v, %v) = false, want the cause preserved", err, tc.err)
			}
			if retryable(err) != tc.wantRetryable {
				t.Errorf("retryable = %v, want %v", retryable(err), tc.wantRetryable)
			}
		})
	}
}

// TestLoadFactsByKindForScopeGenerationsGuardsEmptyInputs pins that no pairs
// or a blank kind short-circuit before the loader is consulted through any
// entry point.
func TestLoadFactsByKindForScopeGenerationsGuardsEmptyInputs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		pairs    []ScopeGenerationPair
		factKind string
	}{
		{name: "nil pairs", pairs: nil, factKind: "scanner_worker.analysis"},
		{name: "empty pairs", pairs: []ScopeGenerationPair{}, factKind: "scanner_worker.analysis"},
		{name: "empty kind", pairs: testPairs, factKind: ""},
		{name: "blank kind", pairs: testPairs, factKind: "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			l := &pairLoader{result: []facts.Envelope{{FactID: "should-not-be-seen"}}}
			got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, tc.pairs, tc.factKind)
			if err != nil {
				t.Fatalf("LoadFactsByKindForScopeGenerations returned %v", err)
			}
			if got != nil {
				t.Errorf("got %v, want nil — the guard must short-circuit", got)
			}
			if l.calls != 0 || l.sawAll || l.sawByKind {
				t.Error("loader was consulted despite an empty guard input")
			}
		})
	}
}

// TestLoadFactsByKindForScopeGenerationsFallsBackPerPair pins the serial
// fallback: one LoadFactsForKinds per pair, in pair order, each scoped to
// the single kind, concatenated in pair order. A pair with no rows
// contributes nothing and does not shift later pairs.
func TestLoadFactsByKindForScopeGenerationsFallsBackPerPair(t *testing.T) {
	t.Parallel()

	l := &perPairKindLoader{byPair: map[string][]facts.Envelope{
		pairKey("scope-a", "gen-a"): {{FactID: "a1"}, {FactID: "a2"}},
		pairKey("scope-c", "gen-c"): {{FactID: "c1"}},
	}}
	got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, testPairs, "scanner_worker.analysis")
	if err != nil {
		t.Fatalf("LoadFactsByKindForScopeGenerations returned %v", err)
	}
	wantCalls := []string{pairKey("scope-a", "gen-a"), pairKey("scope-b", ""), pairKey("scope-c", "gen-c")}
	if !equalStrings(l.calls, wantCalls) {
		t.Fatalf("calls = %v, want one per pair in order %v", l.calls, wantCalls)
	}
	for i, kinds := range l.kinds {
		if !equalStrings(kinds, []string{"scanner_worker.analysis"}) {
			t.Errorf("kinds[%d] = %v, want the single trimmed kind", i, kinds)
		}
	}
	if !equalStrings(factIDs(got), []string{"a1", "a2", "c1"}) {
		t.Errorf("got %v, want pairs concatenated in order with the empty pair skipped", factIDs(got))
	}
}

// TestLoadFactsByKindForScopeGenerationsFallbackStopsOnFirstError pins that
// the serial fallback stops at the first failing pair, returns no partial
// result, and keeps the classified cause.
func TestLoadFactsByKindForScopeGenerationsFallbackStopsOnFirstError(t *testing.T) {
	t.Parallel()

	boom := fmt.Errorf("reading pair: %w", io.ErrUnexpectedEOF)
	l := &perPairKindLoader{
		byPair: map[string][]facts.Envelope{
			pairKey("scope-a", "gen-a"): {{FactID: "a1"}},
			pairKey("scope-c", "gen-c"): {{FactID: "c1"}},
		},
		errOn: pairKey("scope-b", ""),
		err:   boom,
	}
	got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, testPairs, "scanner_worker.analysis")
	if got != nil {
		t.Errorf("got %v, want nil on error", got)
	}
	if !errors.Is(err, boom) {
		t.Fatalf("errors.Is(%v, %v) = false, want the cause preserved", err, boom)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("errors.Is(%v, io.ErrUnexpectedEOF) = false", err)
	}
	if !retryable(err) {
		t.Error("fallback transport error must stay retryable through LoadFactsForKinds classification")
	}
	wantCalls := []string{pairKey("scope-a", "gen-a"), pairKey("scope-b", "")}
	if !equalStrings(l.calls, wantCalls) {
		t.Errorf("calls = %v, want the fallback to stop at the failing pair %v", l.calls, wantCalls)
	}
}

// TestLoadFactsByKindForScopeGenerationsFallsBackToListFacts pins that a
// loader with neither extension still serves every pair through the base
// port, once per pair.
func TestLoadFactsByKindForScopeGenerationsFallsBackToListFacts(t *testing.T) {
	t.Parallel()

	l := &countingPlainLoader{}
	got, err := LoadFactsByKindForScopeGenerations(context.Background(), l, testPairs, "scanner_worker.analysis")
	if err != nil {
		t.Fatalf("LoadFactsByKindForScopeGenerations returned %v", err)
	}
	if l.calls != len(testPairs) {
		t.Fatalf("ListFacts calls = %d, want one per pair", l.calls)
	}
	want := []string{pairKey("scope-a", "gen-a"), pairKey("scope-b", ""), pairKey("scope-c", "gen-c")}
	if !equalStrings(factIDs(got), want) {
		t.Errorf("got %v, want %v", factIDs(got), want)
	}
}
