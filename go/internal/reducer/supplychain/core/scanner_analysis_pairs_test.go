// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
)

// batchedScannerAnalysisLoader implements the batched scope-generation
// extension over the same per-scope fixture the serial fake serves, and
// records the pair count of every batched call. It deliberately returns an
// error from the per-pair entry points so a regression to serial loading
// fails loudly instead of silently passing through the fallback.
type batchedScannerAnalysisLoader struct {
	factsByScope map[string][]facts.Envelope
	err          error

	callSizes []int
	kinds     []string
}

func (l *batchedScannerAnalysisLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, errors.New("batched loader must not be asked for a whole generation")
}

func (l *batchedScannerAnalysisLoader) ListFactsByKind(
	context.Context, string, string, []string,
) ([]facts.Envelope, error) {
	return nil, errors.New("batched loader must not be asked per pair")
}

func (l *batchedScannerAnalysisLoader) ListFactsByKindForScopeGenerations(
	_ context.Context,
	pairs []factload.ScopeGenerationPair,
	factKind string,
) ([]facts.Envelope, error) {
	l.callSizes = append(l.callSizes, len(pairs))
	l.kinds = append(l.kinds, factKind)
	if l.err != nil {
		return nil, l.err
	}
	var out []facts.Envelope
	for _, pair := range pairs {
		out = append(out, l.factsByScope[scanScopedFactLoaderKey(pair.ScopeID, pair.GenerationID)]...)
	}
	return out, nil
}

func scannerAnalysisPairFixture(
	count int,
	rowsFor func(i int) []string,
) ([]facts.Envelope, map[string][]facts.Envelope) {
	envelopes := make([]facts.Envelope, 0, count)
	factsByScope := make(map[string][]facts.Envelope, count)
	for i := range count {
		scopeID := fmt.Sprintf("scan-%04d", i)
		generationID := fmt.Sprintf("gen-%04d", i)
		envelopes = append(envelopes, facts.Envelope{
			FactID:       fmt.Sprintf("os-%04d", i),
			FactKind:     chain.VulnerabilityOSPackageFactKind,
			ScopeID:      scopeID,
			GenerationID: generationID,
		})
		for _, factID := range rowsFor(i) {
			factsByScope[scanScopedFactLoaderKey(scopeID, generationID)] = append(
				factsByScope[scanScopedFactLoaderKey(scopeID, generationID)],
				facts.Envelope{
					FactID:       factID,
					FactKind:     facts.ScannerWorkerAnalysisFactKind,
					ScopeID:      scopeID,
					GenerationID: generationID,
				},
			)
		}
	}
	return envelopes, factsByScope
}

func envelopeFactIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

func sameFactIDs(got, want []facts.Envelope) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].FactID != want[i].FactID {
			return false
		}
	}
	return true
}

// TestScannerAnalysisScopeFactsBatchesPairs pins #13036: a loader with the
// batched extension is called once per <=256-pair chunk, never once per pair.
func TestScannerAnalysisScopeFactsBatchesPairs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		count     int
		wantSizes []int
	}{
		{name: "single chunk", count: 10, wantSizes: []int{10}},
		{name: "exact chunk", count: supplyChainImpactFilterChunkSize, wantSizes: []int{supplyChainImpactFilterChunkSize}},
		{name: "chunk plus remainder", count: 260, wantSizes: []int{supplyChainImpactFilterChunkSize, 4}},
		{name: "two chunks plus remainder", count: 520, wantSizes: []int{supplyChainImpactFilterChunkSize, supplyChainImpactFilterChunkSize, 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes, factsByScope := scannerAnalysisPairFixture(tc.count, func(i int) []string {
				return []string{fmt.Sprintf("analysis-%04d", i)}
			})
			loader := &batchedScannerAnalysisLoader{factsByScope: factsByScope}
			handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader}
			loaded, err := handler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), envelopes, nil)
			if err != nil {
				t.Fatalf("load error = %v", err)
			}
			if len(loaded) != tc.count {
				t.Fatalf("loaded = %d, want one analysis per pair (%d)", len(loaded), tc.count)
			}
			if len(loader.callSizes) != len(tc.wantSizes) {
				t.Fatalf("batched calls = %v, want chunk sizes %v", loader.callSizes, tc.wantSizes)
			}
			for i := range tc.wantSizes {
				if loader.callSizes[i] != tc.wantSizes[i] {
					t.Fatalf("batched calls = %v, want chunk sizes %v", loader.callSizes, tc.wantSizes)
				}
				if loader.kinds[i] != facts.ScannerWorkerAnalysisFactKind {
					t.Errorf("kinds[%d] = %q, want %q", i, loader.kinds[i], facts.ScannerWorkerAnalysisFactKind)
				}
			}
		})
	}
}

// TestScannerAnalysisScopeFactsBudgetParityWithSerial is the differential
// proof that batching changed only the query count: for every budget limit,
// the batched path must return the exact loaded set, budget.used, and
// exhausted() state the serial per-pair loop (the scan-scoped fake, which
// only implements ListFactsByKind) returns — including cutoffs mid-chunk, at
// pair 256, and at pair 257.
func TestScannerAnalysisScopeFactsBudgetParityWithSerial(t *testing.T) {
	t.Parallel()

	rowsFor := func(i int) []string {
		switch i % 4 {
		case 0:
			return nil
		case 1:
			return []string{fmt.Sprintf("analysis-%04d", i)}
		case 2:
			// A fact id shared with a later pair: the dedup must charge the
			// same delta on both paths.
			return []string{"analysis-shared", fmt.Sprintf("analysis-%04d", i)}
		default:
			return []string{fmt.Sprintf("analysis-%04d-a", i), fmt.Sprintf("analysis-%04d-b", i)}
		}
	}
	envelopes, factsByScope := scannerAnalysisPairFixture(600, rowsFor)

	for _, limit := range []int{0, 1, 3, 7, 100, 255, 256, 257, 511, 512, 5000} {
		t.Run(fmt.Sprintf("limit=%d", limit), func(t *testing.T) {
			t.Parallel()

			serialLoader := &scanScopedSupplyChainImpactFactLoader{factsByScope: factsByScope}
			serialBudget := &evidence.SupplyChainImpactEvidenceBudget{Limit: limit}
			serialHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: serialLoader}
			want, err := serialHandler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), envelopes, serialBudget)
			if err != nil {
				t.Fatalf("serial load error = %v", err)
			}

			batchedLoader := &batchedScannerAnalysisLoader{factsByScope: factsByScope}
			batchedBudget := &evidence.SupplyChainImpactEvidenceBudget{Limit: limit}
			batchedHandler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: batchedLoader}
			got, err := batchedHandler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), envelopes, batchedBudget)
			if err != nil {
				t.Fatalf("batched load error = %v", err)
			}

			if !sameFactIDs(got, want) {
				t.Fatalf("loaded fact ids differ:\n batched %v\n serial  %v", envelopeFactIDs(got), envelopeFactIDs(want))
			}
			if batchedBudget.Used != serialBudget.Used {
				t.Errorf("budget.used = %d, want serial %d", batchedBudget.Used, serialBudget.Used)
			}
			if batchedBudget.Exhausted() != serialBudget.Exhausted() {
				t.Errorf("budget.exhausted() = %v, want serial %v", batchedBudget.Exhausted(), serialBudget.Exhausted())
			}
		})
	}
}

// TestScannerAnalysisScopeFactsStopsIssuingChunksWhenBudgetSpent pins that a
// budget spent inside one chunk stops the stage: later chunks are never
// queried, matching the serial loop's break.
func TestScannerAnalysisScopeFactsStopsIssuingChunksWhenBudgetSpent(t *testing.T) {
	t.Parallel()

	envelopes, factsByScope := scannerAnalysisPairFixture(600, func(i int) []string {
		return []string{fmt.Sprintf("analysis-%04d", i)}
	})

	for _, tc := range []struct {
		name      string
		limit     int
		wantCalls int
		wantRows  int
	}{
		{name: "spent mid first chunk", limit: 5, wantCalls: 1, wantRows: 6},
		{name: "spent at pair 256", limit: 255, wantCalls: 1, wantRows: 256},
		{name: "spent at pair 257", limit: 256, wantCalls: 2, wantRows: 257},
		{name: "spent in third chunk", limit: 519, wantCalls: 3, wantRows: 520},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			loader := &batchedScannerAnalysisLoader{factsByScope: factsByScope}
			budget := &evidence.SupplyChainImpactEvidenceBudget{Limit: tc.limit}
			handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader}
			loaded, err := handler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), envelopes, budget)
			if err != nil {
				t.Fatalf("load error = %v", err)
			}
			if len(loader.callSizes) != tc.wantCalls {
				t.Errorf("batched calls = %v, want %d calls", loader.callSizes, tc.wantCalls)
			}
			if len(loaded) != tc.wantRows {
				t.Errorf("loaded = %d, want %d (the crossing load is kept, the tail is not)", len(loaded), tc.wantRows)
			}
			if !budget.Exhausted() {
				t.Error("budget must report exhausted after the cutoff")
			}
		})
	}
}

// TestScannerAnalysisScopeFactsPairGroupingEdges pins the grouping rules a
// plain ordered fixture cannot distinguish: a row belongs to a pair only
// when BOTH its scope and its generation name that pair, and a row naming
// no remaining pair at all still belongs to the pair whose read returned
// it. Each case cuts the budget at the first pair so a row attributed to
// the wrong group changes the loaded set and the charge.
func TestScannerAnalysisScopeFactsPairGroupingEdges(t *testing.T) {
	t.Parallel()

	osPackage := func(scopeID, generationID string) facts.Envelope {
		return facts.Envelope{
			FactID:       "os-" + scopeID + "-" + generationID,
			FactKind:     chain.VulnerabilityOSPackageFactKind,
			ScopeID:      scopeID,
			GenerationID: generationID,
		}
	}
	analysis := func(factID, scopeID, generationID string) facts.Envelope {
		return facts.Envelope{
			FactID:       factID,
			FactKind:     facts.ScannerWorkerAnalysisFactKind,
			ScopeID:      scopeID,
			GenerationID: generationID,
		}
	}

	for _, tc := range []struct {
		name         string
		envelopes    []facts.Envelope
		factsByScope map[string][]facts.Envelope
		wantIDs      []string
	}{
		{
			name:      "same scope, generation decides",
			envelopes: []facts.Envelope{osPackage("scan", "gen-1"), osPackage("scan", "gen-2")},
			factsByScope: map[string][]facts.Envelope{
				scanScopedFactLoaderKey("scan", "gen-1"): {analysis("a-gen-1", "scan", "gen-1")},
				scanScopedFactLoaderKey("scan", "gen-2"): {analysis("a-gen-2", "scan", "gen-2")},
			},
			wantIDs: []string{"a-gen-1"},
		},
		{
			name:      "same generation, scope decides",
			envelopes: []facts.Envelope{osPackage("scan-1", "gen"), osPackage("scan-2", "gen")},
			factsByScope: map[string][]facts.Envelope{
				scanScopedFactLoaderKey("scan-1", "gen"): {analysis("a-scan-1", "scan-1", "gen")},
				scanScopedFactLoaderKey("scan-2", "gen"): {analysis("a-scan-2", "scan-2", "gen")},
			},
			wantIDs: []string{"a-scan-1"},
		},
		{
			name:      "row naming no pair stays with its own pair",
			envelopes: []facts.Envelope{osPackage("scan-1", "gen-1"), osPackage("scan-2", "gen-2")},
			factsByScope: map[string][]facts.Envelope{
				scanScopedFactLoaderKey("scan-1", "gen-1"): {analysis("a-unscoped", "", "")},
				scanScopedFactLoaderKey("scan-2", "gen-2"): {analysis("a-scan-2", "scan-2", "gen-2")},
			},
			wantIDs: []string{"a-unscoped"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			loader := &batchedScannerAnalysisLoader{factsByScope: tc.factsByScope}
			budget := &evidence.SupplyChainImpactEvidenceBudget{Limit: 0}
			handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader}
			loaded, err := handler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), tc.envelopes, budget)
			if err != nil {
				t.Fatalf("load error = %v", err)
			}
			if got := envelopeFactIDs(loaded); fmt.Sprint(got) != fmt.Sprint(tc.wantIDs) {
				t.Fatalf("loaded = %v, want %v (first pair only: its charge crosses the zero budget)", got, tc.wantIDs)
			}
			if budget.Used != 1 {
				t.Errorf("budget.used = %d, want 1 (only the first pair's row charged)", budget.Used)
			}
			if !budget.Exhausted() {
				t.Error("budget must report exhausted")
			}
		})
	}
}

// TestScannerAnalysisScopeFactsBatchedErrorPropagates pins that a batched
// read failure returns no partial evidence and keeps the classified cause,
// exactly like the serial loop's first failing pair.
func TestScannerAnalysisScopeFactsBatchedErrorPropagates(t *testing.T) {
	t.Parallel()

	envelopes, factsByScope := scannerAnalysisPairFixture(3, func(i int) []string {
		return []string{fmt.Sprintf("analysis-%04d", i)}
	})
	boom := fmt.Errorf("batch read: %w", io.ErrUnexpectedEOF)
	loader := &batchedScannerAnalysisLoader{factsByScope: factsByScope, err: boom}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader}
	loaded, err := handler.loadSupplyChainImpactScannerAnalysisScopeFacts(context.Background(), envelopes, nil)
	if loaded != nil {
		t.Errorf("loaded = %v, want nil on error", envelopeFactIDs(loaded))
	}
	if !errors.Is(err, boom) {
		t.Fatalf("errors.Is(%v, boom) = false", err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("errors.Is(%v, io.ErrUnexpectedEOF) = false", err)
	}
	var retryable interface{ Retryable() bool }
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Error("batched transport error must stay retryable through factload classification")
	}
}
