// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// inputKinds returns the pack's input fact kinds: own is every kind the run
// reads for its own scope and generation, cross is the subset some
// cross_scope input also reads from other scopes. Both are sorted and
// deduplicated.
func inputKinds(p pack.Pack) (own, cross []string) {
	for _, in := range p.Inputs {
		own = append(own, in.FactKind)
		if in.Scope == pack.ScopeCross {
			cross = append(cross, in.FactKind)
		}
	}
	slices.Sort(own)
	slices.Sort(cross)
	return slices.Compact(own), slices.Compact(cross)
}

// loadFacts reads every pack input inside ONE reader snapshot, so the inputs
// share a single point-in-time view. The intent's own scope is always read at
// the intent's generation, for every input kind, so that generation governs
// that scope even when a kind feeds both a same_scope and a cross_scope input.
// cross_scope kinds then add only rows from OTHER scopes' active generations;
// an active-generation row of the intent's own scope is never used, so it
// cannot shadow or duplicate the intent's generation. The reader's own
// *RowLimitExceededError and *DeltaBaseRefusedError reach the caller wrapped
// with %w, so retry and dead-letter classification downstream still matches
// them.
func (h Handler) loadFacts(ctx context.Context, intent reducercontract.Intent) ([]evaluator.Fact, error) {
	own, cross := inputKinds(h.Pack.Pack)
	var out []evaluator.Fact
	seen := map[string]struct{}{}
	add := func(rows []evaluatorSource, foreignOnly bool) {
		for _, row := range rows {
			if row.tombstone || (foreignOnly && row.fact.ScopeID == intent.ScopeID) {
				continue
			}
			key := row.fact.ScopeID + "\x00" + row.fact.ID
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, row.fact)
		}
	}
	err := h.Reader.WithSnapshot(ctx, func(fr FactReader) error {
		if len(own) > 0 {
			envs, err := fr.ListFactsByKind(ctx, intent.ScopeID, intent.GenerationID, own)
			if err != nil {
				return fmt.Errorf("list same-scope facts: %w", err)
			}
			add(toSources(envs), false)
		}
		if len(cross) > 0 {
			envs, err := fr.ListActiveFactsByKinds(ctx, cross)
			if err != nil {
				return fmt.Errorf("list cross-scope facts: %w", err)
			}
			add(toSources(envs), true)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load rule-pack inputs for domain %s: %w", h.Pack.Domain, err)
	}
	return out, nil
}
