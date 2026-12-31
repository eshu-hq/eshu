// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package functions

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

// SummaryFactLoader loads raw code_function_summary fact envelopes for one
// scope generation through a FactKindLister seam, satisfying both
// summary.Loader and summary.GraphIDLoader.
type SummaryFactLoader struct {
	facts FactKindLister
}

// NewSummaryFactLoader binds a Postgres-backed code_function_summary fact
// loader.
func NewSummaryFactLoader(facts FactKindLister) SummaryFactLoader {
	return SummaryFactLoader{facts: facts}
}

// LoadCodeFunctionSummaryFacts implements summary.Loader by
// scanning the raw code_function_summary fact envelopes for one scope
// generation. The reducer handler decodes them through the typed contracts
// seam (ExtractEffects /
// ExtractGraphIDs) so a fact missing its required
// function_id dead-letters as an input_invalid quarantine instead of being
// silently dropped (Contract System v1 Wave 4f S2, issue #4754). Tombstones
// are filtered by the decode seam, not here.
func (l SummaryFactLoader) LoadCodeFunctionSummaryFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	if l.facts == nil {
		return nil, fmt.Errorf("code function summary fact lister is required")
	}
	return l.facts.ListFactsByKind(ctx, scopeID, generationID, []string{code.FunctionSummaryFactKind})
}

// LoadCodeFunctionGraphIDFacts implements summary.GraphIDLoader by
// scanning the same raw code_function_summary fact envelopes
// LoadCodeFunctionSummaryFacts returns; the reducer handler derives the
// FunctionID->graph-uid map from them. It is a distinct method so the graph-id
// store wiring stays independent of the summary store's.
func (l SummaryFactLoader) LoadCodeFunctionGraphIDFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	if l.facts == nil {
		return nil, fmt.Errorf("code function graph id fact lister is required")
	}
	return l.facts.ListFactsByKind(ctx, scopeID, generationID, []string{code.FunctionSummaryFactKind})
}
