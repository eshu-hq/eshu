// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// run holds the state of one Evaluate call. Nothing here is shared between
// calls or goroutines.
type run struct {
	p pack.Pack
	// targetScope, when set, limits every same_scope input to that scope's
	// facts; cross_scope inputs still read every scope.
	targetScope string
	digest      string
	facts       []Fact
	inputs      map[string]pack.Input
	rules       map[string]pack.Rule
	rc          regexCache
	records     map[string][]record
	indexes     map[string]*indexData
	matches     map[string][]matchRecord
	stats       Stats
}

// Evaluate applies a validated pack to facts and returns decisions and intents.
//
// The result is a pure function of the pack and the set of facts: facts are
// sorted by (Kind, ScopeID, ID) before any rule runs, so input order never
// matters. Evaluate fails closed. It returns an error, never a truncated
// result, when a fact is malformed or duplicated, when the input exceeds the
// pack's max_input_facts, or when the emitted intents would exceed max_intents.
func Evaluate(p pack.Pack, facts []Fact) (Result, error) {
	return EvaluateForScope(p, "", facts)
}

// EvaluateForScope is Evaluate for a run that owns one scope. When
// targetScopeID is non-empty, a same_scope input extracts only facts whose
// ScopeID equals it, so a fact kind shared between a same_scope and a
// cross_scope input never makes a foreign scope's facts the run's own subject.
// cross_scope inputs still extract every scope. An empty targetScopeID is
// exactly Evaluate.
func EvaluateForScope(p pack.Pack, targetScopeID string, facts []Fact) (Result, error) {
	p = p.Normalized()
	if err := p.Validate(); err != nil {
		return Result{}, err
	}
	digest, err := p.Digest()
	if err != nil {
		return Result{}, err
	}
	sorted, err := prepareFacts(p, facts)
	if err != nil {
		return Result{}, err
	}
	r := &run{
		p: p, digest: digest, facts: sorted, targetScope: targetScopeID,
		inputs: map[string]pack.Input{}, rules: map[string]pack.Rule{},
		rc:      regexCache{},
		records: map[string][]record{}, indexes: map[string]*indexData{},
		matches: map[string][]matchRecord{},
		stats: Stats{
			Facts:    len(sorted),
			ByState:  map[model.CandidateState]int{},
			ByReason: map[string]int{},
		},
	}
	for _, in := range p.Inputs {
		r.inputs[in.Name] = in
	}
	for _, rule := range p.Rules {
		r.rules[rule.Name] = rule
	}
	return r.execute()
}

func prepareFacts(p pack.Pack, facts []Fact) ([]Fact, error) {
	if len(facts) > p.Limits.MaxInputFacts {
		return nil, fmt.Errorf("%w: %d facts, pack allows %d", ErrInputLimit, len(facts), p.Limits.MaxInputFacts)
	}
	sorted := slices.Clone(facts)
	for _, f := range sorted {
		if f.ID == "" || f.Kind == "" || f.ScopeID == "" {
			return nil, fmt.Errorf("%w: id, kind, and scope id are required (id=%q kind=%q scope=%q)", ErrInvalidFact, f.ID, f.Kind, f.ScopeID)
		}
		if f.TruthLevel != "" && !f.TruthLevel.Valid() {
			return nil, fmt.Errorf("%w: fact %q has unknown truth level %q", ErrInvalidFact, f.ID, f.TruthLevel)
		}
	}
	slices.SortStableFunc(sorted, func(a, b Fact) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ScopeID, b.ScopeID), cmp.Compare(a.ID, b.ID))
	})
	for i := 1; i < len(sorted); i++ {
		a, b := sorted[i-1], sorted[i]
		if a.Kind == b.Kind && a.ScopeID == b.ScopeID && a.ID == b.ID {
			return nil, fmt.Errorf("%w: duplicate fact kind=%q scope=%q id=%q", ErrInvalidFact, a.Kind, a.ScopeID, a.ID)
		}
	}
	return sorted, nil
}

// admitFanoutByLeft counts how many admit rules consume each extract_key rule
// via a match rule. Every record emitted by such an extract_key rule produces
// at least that many distinct admission_decision intents (decision IDs include
// admit rule, left rule, scope, fact ID, and for_each ord), so exceeding
// limits.max_intents during extraction can never succeed downstream.
func (r *run) admitFanoutByLeft() map[string]int {
	byMatch := make(map[string]int)
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindAdmit {
			byMatch[rule.Match]++
		}
	}
	byLeft := make(map[string]int)
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindMatch || rule.Kind == pack.RuleKindRollup {
			if n := byMatch[rule.Name]; n > 0 {
				byLeft[rule.Left] += n
			}
		}
	}
	return byLeft
}

func (r *run) checkDecisionLimit() error {
	total := 0
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindAdmit {
			total += len(r.matches[rule.Match])
			if total > r.p.Limits.MaxIntents {
				return fmt.Errorf("%w: pack allows %d intents", ErrIntentLimit, r.p.Limits.MaxIntents)
			}
		}
	}
	return nil
}

func (r *run) execute() (Result, error) {
	fanoutByLeft := r.admitFanoutByLeft()
	plannedDecisions := 0
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindExtractKey {
			fanout := fanoutByLeft[rule.Name]
			maxIntentRecords := -1
			if fanout > 0 {
				maxIntentRecords = (r.p.Limits.MaxIntents - plannedDecisions) / fanout
			}
			maxTotalRecords := pack.HardMaxRecords - r.stats.Records
			recs, err := r.extract(rule, maxIntentRecords, maxTotalRecords)
			if err != nil {
				return Result{}, err
			}
			r.records[rule.Name] = recs
			r.stats.Records += len(recs)
			plannedDecisions += len(recs) * fanout
		}
	}
	for _, ix := range r.p.Indexes {
		r.indexes[ix.Name] = r.buildIndex(ix)
	}
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindMatch {
			r.matches[rule.Name] = r.match(rule)
		}
	}
	for _, rule := range r.p.Rules {
		if rule.Kind == pack.RuleKindRollup {
			r.matches[rule.Name] = r.rollup(rule)
		}
	}
	if err := r.checkDecisionLimit(); err != nil {
		return Result{}, err
	}
	cands := r.admitAll()
	intents, err := r.emitAll(cands)
	if err != nil {
		return Result{}, err
	}
	decisions := make([]Decision, len(cands))
	for i, c := range cands {
		decisions[i] = *c.d
	}
	for _, d := range decisions {
		r.stats.ByState[d.State]++
		if d.TruthClamped {
			r.stats.Clamped++
		}
		if d.Reason != "" {
			r.stats.ByReason[d.Reason]++
		}
	}
	r.stats.Decisions = len(decisions)
	r.stats.Intents = len(intents)
	return Result{
		PackName: r.p.Metadata.Name, PackVersion: r.p.Metadata.Version, PackDigest: r.digest,
		Decisions: decisions, Intents: intents, Stats: r.stats,
	}, nil
}
