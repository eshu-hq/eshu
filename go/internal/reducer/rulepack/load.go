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
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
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
// share a single point-in-time view. When the pack configures delta_retraction,
// same-scope repository facts are read in the same snapshot to classify
// full-snapshot vs delta repositories; repository envelopes are only forwarded
// to the evaluator if the pack declares repository as an input.
// The intent's own scope is always read at the intent's generation, for every
// input kind, so that generation governs that scope even when a kind feeds
// both a same_scope and a cross_scope input. cross_scope kinds then add only
// rows from OTHER scopes' active generations; an active-generation row of the
// intent's own scope is never used, so it cannot shadow or duplicate the
// intent's generation. The reader's own *RowLimitExceededError and
// *DeltaBaseRefusedError reach the caller wrapped with %w, so retry and
// dead-letter classification downstream still matches them.
func (h Handler) loadFacts(ctx context.Context, intent reducercontract.Intent) ([]evaluator.Fact, repoDeltaScope, error) {
	own, cross := inputKinds(h.Pack.Pack)
	declaresRepo := slices.Contains(own, factload.FactKindRepository)
	queryOwn := own
	if h.Pack.DeltaRetraction != nil && !declaresRepo {
		queryOwn = append(slices.Clone(own), factload.FactKindRepository)
		slices.Sort(queryOwn)
	}
	var out []evaluator.Fact
	var deltaScope repoDeltaScope
	seen := map[string]struct{}{}
	add := func(rows []evaluatorSource, foreignOnly bool, skipRepo bool) {
		for _, row := range rows {
			if row.tombstone || (foreignOnly && row.fact.ScopeID == intent.ScopeID) {
				continue
			}
			if skipRepo && row.fact.Kind == factload.FactKindRepository {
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
		if len(queryOwn) > 0 {
			envs, err := fr.ListFactsByKind(ctx, intent.ScopeID, intent.GenerationID, queryOwn)
			if err != nil {
				return fmt.Errorf("list same-scope facts: %w", err)
			}
			if h.Pack.DeltaRetraction != nil {
				deltaScope = buildRepoDeltaScope(envs)
			}
			add(toSources(envs), false, h.Pack.DeltaRetraction != nil && !declaresRepo)
		}
		if len(cross) > 0 {
			envs, err := fr.ListActiveFactsByKinds(ctx, cross)
			if err != nil {
				return fmt.Errorf("list cross-scope facts: %w", err)
			}
			add(toSources(envs), true, false)
		}
		return nil
	})
	if err != nil {
		return nil, repoDeltaScope{}, fmt.Errorf("load rule-pack inputs for domain %s: %w", h.Pack.Domain, err)
	}
	return out, deltaScope, nil
}
