// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
)

// loadSupplyChainImpactScannerAnalysisScopeFacts loads the sibling
// scanner_worker.analysis fact for every distinct os_package scan scope
// already present in envelopes. supplyChainImpactFactKinds intentionally
// omits ScannerWorkerAnalysisFactKind from the intent-scope base load: in
// production the analysis fact lives in the os_package's own scan scope, not
// the intent's vulnerability-intelligence scope, so it can only be reached by
// querying each os_package's ScopeID+GenerationID directly. Without this
// stage classifySupplyChainImpactPackage's digest join
// (supplychainmodel.ScopeGenerationKey) never has a scanner analysis to match and
// SubjectDigest stays blank for every os_package finding.
//
// Pairs are read through factload.LoadFactsByKindForScopeGenerations in
// chunks of supplyChainImpactFilterChunkSize when the loader carries the
// batched extension (#13036): one query answers a whole chunk. A loader
// without the extension keeps the original serial loop below, one
// LoadFactsForKinds per pair, so its reads still stop the moment the budget
// is spent instead of paying for the rest of a chunk the pass will discard.
//
// The budget contract is unchanged from the serial loop: rows stay grouped
// by pair in pair order on both paths, each pair is charged once, and the
// stage returns the moment a charge reports the budget spent — on the
// batched path the uncharged tail of the chunk is discarded and later
// chunks are never queried. The loaded set, budget.used, and
// budget.exhausted() therefore match the serial loop byte-for-byte, which
// TestScannerAnalysisScopeFactsBudgetParityWithSerial proves differentially.
func (h SupplyChainImpactHandler) loadSupplyChainImpactScannerAnalysisScopeFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *evidence.SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, error) {
	localPairs := version.SupplyChainImpactOSPackageScopeGenerationPairs(envelopes)
	if _, batched := h.FactLoader.(factload.ScopeGenerationFactKindLoader); !batched {
		return h.loadSupplyChainImpactScannerAnalysisScopeFactsSerial(ctx, localPairs, budget)
	}
	var loaded []facts.Envelope
	for start := 0; start < len(localPairs); start += supplyChainImpactFilterChunkSize {
		pairs := scannerAnalysisScopeGenerationChunk(localPairs[start:min(start+supplyChainImpactFilterChunkSize, len(localPairs))])
		rows, err := factload.LoadFactsByKindForScopeGenerations(ctx, h.FactLoader, pairs, facts.ScannerWorkerAnalysisFactKind)
		if err != nil {
			return nil, err
		}
		cursor := 0
		for i, pair := range pairs {
			groupEnd := scannerAnalysisPairGroupEnd(rows, cursor, pair, pairs[i+1:])
			before := len(loaded)
			loaded = evidence.AppendUniqueSupplyChainImpactFacts(loaded, rows[cursor:groupEnd]...)
			cursor = groupEnd
			if !budget.Charge(len(loaded) - before) {
				return loaded, nil
			}
		}
	}
	return loaded, nil
}

// loadSupplyChainImpactScannerAnalysisScopeFactsSerial is the pre-#13036
// per-pair loop, kept for loaders without the batched extension: every pair
// is queried in order and charged immediately, so the reads stop as soon as
// the evidence budget is spent, exactly as
// TestSupplyChainImpactChunkedStagesStopWhenTheBudgetIsSpent pins.
func (h SupplyChainImpactHandler) loadSupplyChainImpactScannerAnalysisScopeFactsSerial(
	ctx context.Context,
	localPairs []version.SupplyChainImpactScopeGenerationPair,
	budget *evidence.SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	for _, pair := range localPairs {
		scoped, err := factload.LoadFactsForKinds(
			ctx,
			h.FactLoader,
			pair.ScopeID,
			pair.GenerationID,
			[]string{facts.ScannerWorkerAnalysisFactKind},
		)
		if err != nil {
			return nil, err
		}
		before := len(loaded)
		loaded = evidence.AppendUniqueSupplyChainImpactFacts(loaded, scoped...)
		if !budget.Charge(len(loaded) - before) {
			break
		}
	}
	return loaded, nil
}

// scannerAnalysisScopeGenerationChunk converts one chunk of local pairs to
// the factload pair shape, preserving order.
func scannerAnalysisScopeGenerationChunk(localPairs []version.SupplyChainImpactScopeGenerationPair) []factload.ScopeGenerationPair {
	pairs := make([]factload.ScopeGenerationPair, 0, len(localPairs))
	for _, pair := range localPairs {
		pairs = append(pairs, factload.ScopeGenerationPair{ScopeID: pair.ScopeID, GenerationID: pair.GenerationID})
	}
	return pairs
}

// scannerAnalysisPairGroupEnd returns the end of pair's contiguous row group
// starting at cursor. A row belongs to the group when it names pair, or when
// it names no later pair at all: the batched SQL and the per-pair fallback
// both return rows grouped by pair in pair order, so a row naming a later
// pair closes this group (an empty group when it is the first row), while a
// row naming none of the remaining pairs can only have come from this pair's
// fallback read through a loader that leaves envelope scope fields unset.
// Duplicate pairs collapse harmlessly: the second occurrence's rows name the
// same pair, so they join this group and dedup to a zero charge for the
// duplicate, exactly as re-querying the pair would.
func scannerAnalysisPairGroupEnd(
	rows []facts.Envelope,
	cursor int,
	pair factload.ScopeGenerationPair,
	later []factload.ScopeGenerationPair,
) int {
	end := cursor
	for end < len(rows) {
		if scannerAnalysisRowMatchesPair(rows[end], pair) {
			end++
			continue
		}
		// The switch states the two ways a row can fail to name this pair:
		// it names a later pair, which closes the group, or it names none
		// of the remaining pairs, which can only be this pair's own row.
		switch {
		case scannerAnalysisRowMatchesAnyPair(rows[end], later):
			return end
		default:
			end++
		}
	}
	return end
}

func scannerAnalysisRowMatchesAnyPair(envelope facts.Envelope, pairs []factload.ScopeGenerationPair) bool {
	for _, pair := range pairs {
		if scannerAnalysisRowMatchesPair(envelope, pair) {
			return true
		}
	}
	return false
}

func scannerAnalysisRowMatchesPair(envelope facts.Envelope, pair factload.ScopeGenerationPair) bool {
	return strings.TrimSpace(envelope.ScopeID) == pair.ScopeID &&
		strings.TrimSpace(envelope.GenerationID) == pair.GenerationID
}
