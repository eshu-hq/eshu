// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package functions

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

// FactKindLister loads one scope generation's raw fact envelopes filtered by
// fact kind. Root storage/postgres.FactStore satisfies it directly.
type FactKindLister interface {
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
}

// SourceFactLoader loads raw code_function_source fact envelopes for one scope
// generation through a FactKindLister seam.
type SourceFactLoader struct {
	facts FactKindLister
}

// NewSourceFactLoader binds a Postgres-backed code_function_source fact loader.
func NewSourceFactLoader(facts FactKindLister) SourceFactLoader {
	return SourceFactLoader{facts: facts}
}

// LoadCodeFunctionSourceFacts implements summary.SourceLoader by
// scanning the raw code_function_source fact envelopes for one scope
// generation. The reducer handler decodes them through the typed contracts
// seam (ExtractSources) so a fact missing its
// required function_id/kind dead-letters as an input_invalid quarantine
// instead of being silently dropped (Contract System v1 Wave 4f S2, issue
// #4754). Tombstones are filtered by the decode seam, not here.
func (l SourceFactLoader) LoadCodeFunctionSourceFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	if l.facts == nil {
		return nil, fmt.Errorf("code function source fact lister is required")
	}
	return l.facts.ListFactsByKind(ctx, scopeID, generationID, []string{code.FunctionSourceFactKind})
}
