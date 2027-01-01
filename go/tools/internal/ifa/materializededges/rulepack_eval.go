// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

func evaluateBundledRulePackEdges(
	domain reducercontract.Domain,
	envelopes []facts.Envelope,
) (rulepack.CompiledPack, []evaluator.Intent, error) {
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		return rulepack.CompiledPack{}, nil, fmt.Errorf("load bundled rule packs: %w", err)
	}
	var compiled rulepack.CompiledPack
	found := false
	for _, p := range packs {
		if p.Domain == domain {
			compiled = p
			found = true
			break
		}
	}
	if !found {
		return rulepack.CompiledPack{}, nil, fmt.Errorf("bundled rule pack for domain %q not found", domain)
	}

	inputKinds := map[string]struct{}{}
	for _, in := range compiled.Pack.Inputs {
		inputKinds[in.FactKind] = struct{}{}
	}
	evalFacts := make([]evaluator.Fact, 0, len(envelopes))
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		if _, ok := inputKinds[env.FactKind]; !ok {
			continue
		}
		id := env.FactID
		if id == "" {
			id = env.StableFactKey
		}
		evalFacts = append(evalFacts, evaluator.Fact{
			ID:         id,
			Kind:       env.FactKind,
			ScopeID:    env.ScopeID,
			Attributes: env.Payload,
			TruthLevel: pack.TruthLevelDerived,
		})
	}
	res, err := evaluator.Evaluate(compiled.Pack, evalFacts)
	if err != nil {
		return compiled, nil, fmt.Errorf("evaluate rule pack %q: %w", compiled.Pack.Metadata.Name, err)
	}
	var edges []evaluator.Intent
	for _, in := range res.Intents {
		if in.Kind == evaluator.IntentEdge && in.State == model.CandidateStateAdmitted {
			edges = append(edges, in)
		}
	}
	slices.SortFunc(edges, func(a, b evaluator.Intent) int {
		if a.From != b.From {
			if a.From < b.From {
				return -1
			}
			return 1
		}
		if a.To < b.To {
			return -1
		}
		if a.To > b.To {
			return 1
		}
		return 0
	})
	return compiled, edges, nil
}
