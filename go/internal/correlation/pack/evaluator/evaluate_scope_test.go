// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

// selfJoinPack reads one fact kind through a same_scope left input and a
// cross_scope right input, the shape a mixed-scope pack declares.
func selfJoinPack() pack.Pack {
	return pack.Pack{
		APIVersion:   "correlation-pack/v1",
		Metadata:     pack.Metadata{Name: "scope-self-join", Version: "1.0.0", Domain: "test"},
		TiePolicy:    pack.TieAbstainAmbiguous,
		TruthCeiling: pack.TruthLevelDerived,
		Limits:       pack.Limits{MaxRules: 8, MaxExpressionDepth: 4, MaxInputFacts: 100, MaxForEach: 8, MaxMatches: 4, MaxIntents: 100},
		Inputs: []pack.Input{
			{Name: "left", FactKind: "thing", Scope: pack.ScopeSame},
			{Name: "right", FactKind: "thing", Scope: pack.ScopeCross},
		},
		Indexes: []pack.Index{{Name: "by_key", Rule: "right_key", ConflictPolicy: pack.ConflictMarkAmbiguous}},
		Rules: []pack.Rule{
			{Name: "left_key", Kind: pack.RuleKindExtractKey, Input: "left", Key: &pack.Expr{Ref: "fact.attributes.peer"}},
			{Name: "right_key", Kind: pack.RuleKindExtractKey, Input: "right", Key: &pack.Expr{Ref: "fact.attributes.name"}},
			{Name: "join", Kind: pack.RuleKindMatch, Left: "left_key", Index: "by_key", MaxMatches: ptr(2)},
			{Name: "admit", Kind: pack.RuleKindAdmit, Match: "join", When: &pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.id"}}, Confidence: ptr(0.9), MinConfidence: ptr(0.8)},
		},
		Retraction: pack.Retraction{Key: &pack.Expr{Ref: "left.id"}},
	}
}

func TestEvaluateForScopeRestrictsSameScopeInputToTarget(t *testing.T) {
	t.Parallel()

	facts := []evaluator.Fact{
		fact("thing", "scope-1", "a1", map[string]any{"name": "a", "peer": "b"}),
		fact("thing", "scope-1", "b1", map[string]any{"name": "b", "peer": "a"}),
		fact("thing", "scope-2", "a2", map[string]any{"name": "a", "peer": "b"}),
	}
	p := selfJoinPack()

	got, err := evaluator.EvaluateForScope(p, "scope-1", facts)
	if err != nil {
		t.Fatalf("EvaluateForScope() error = %v", err)
	}
	lefts := map[string]bool{}
	for _, d := range got.Decisions {
		lefts[d.LeftFactID] = true
	}
	if lefts["a2"] {
		t.Fatalf("scope-1 run decided on a scope-2 fact through the same_scope input: %v", lefts)
	}
	if !lefts["a1"] || !lefts["b1"] {
		t.Fatalf("scope-1 run lost its own facts: %v", lefts)
	}
	// The cross_scope input still sees the foreign scope: a1's peer "b" only
	// exists in scope-1, so pair it with a foreign-only key to prove reach.
	cross := []evaluator.Fact{
		fact("thing", "scope-1", "a1", map[string]any{"name": "a", "peer": "z"}),
		fact("thing", "scope-2", "z2", map[string]any{"name": "z", "peer": "a"}),
	}
	res, err := evaluator.EvaluateForScope(p, "scope-1", cross)
	if err != nil {
		t.Fatalf("EvaluateForScope(cross) error = %v", err)
	}
	d := decisionByLeft(t, res, "a1")
	if d.RightFactID != "z2" {
		t.Fatalf("cross_scope input lost the foreign fact: %+v", d)
	}
	if d.LeftScopeID != "scope-1" || d.RightScopeID != "scope-2" {
		t.Fatalf("decision scopes = %q/%q, want scope-1/scope-2", d.LeftScopeID, d.RightScopeID)
	}

	// An empty target keeps Evaluate's all-scope behavior.
	all, err := evaluator.EvaluateForScope(p, "", facts)
	if err != nil {
		t.Fatal(err)
	}
	ref := mustEvaluate(t, p, facts)
	if len(all.Decisions) != len(ref.Decisions) || len(all.Decisions) <= len(got.Decisions) {
		t.Fatalf("empty target decisions = %d, Evaluate = %d, scoped = %d", len(all.Decisions), len(ref.Decisions), len(got.Decisions))
	}
}
