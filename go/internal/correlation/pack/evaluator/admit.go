// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// candidate pairs a decision with what emit needs to render its outputs.
type candidate struct {
	d     *Decision
	rule  pack.Rule
	match matchRecord
	scope env
}

// decisionEnv is the reference scope downstream of a match or rollup: left,
// key, the for_each element, right, chained joins, join_status, and rollup.
func decisionEnv(m matchRecord) env {
	e := env{"left": factEnvValue(m.left.fact), "key": m.left.key}
	if m.left.varName != "" {
		e[m.left.varName] = m.left.elem
	}
	if m.right != nil {
		e["right"] = factEnvValue(m.right)
	}
	for name, f := range m.joins {
		if f != nil {
			e[name] = factEnvValue(f)
		}
	}
	if len(m.joinStatus) > 0 {
		js := make(map[string]any, len(m.joinStatus))
		for k, v := range m.joinStatus {
			js[k] = v
		}
		e["join_status"] = js
	}
	if m.rollup != nil {
		e["rollup"] = m.rollup
	}
	return e
}

// admitAll turns every match record into one Decision per admit rule, then
// resolves competing admitted candidates with the pack's tie policy. Output is
// sorted by decision ID.
func (r *run) admitAll() []*candidate {
	var all []*candidate
	groups := map[string][]*candidate{}
	var groupOrder []string
	for _, rule := range r.p.Rules {
		if rule.Kind != pack.RuleKindAdmit {
			continue
		}
		for _, m := range r.matches[rule.Match] {
			c := r.judge(rule, m)
			all = append(all, c)
			// Only group_by candidates compete. A candidate without group_by never
			// enters a group, so an untrusted group_by value cannot collide with
			// its decision ID.
			if c.d.State == model.CandidateStateAdmitted && rule.GroupBy != nil {
				if _, seen := groups[c.d.GroupKey]; !seen {
					groupOrder = append(groupOrder, c.d.GroupKey)
				}
				groups[c.d.GroupKey] = append(groups[c.d.GroupKey], c)
			}
		}
	}
	for _, g := range groupOrder {
		r.resolveTies(groups[g])
	}
	slices.SortFunc(all, func(a, b *candidate) int { return cmp.Compare(a.d.ID, b.d.ID) })
	return all
}

// judge decides one candidate before tie resolution. The checks run from the
// join outward and the first failing one names the state: join problems, stale
// evidence, the predicate (false rejects, unknown fails closed), confidence.
func (r *run) judge(rule pack.Rule, m matchRecord) *candidate {
	match := r.rules[m.rule]
	left := r.rules[match.Left]
	d := &Decision{
		Rule:          rule.Name,
		Key:           m.left.key,
		LeftFactID:    m.left.fact.ID,
		LeftScopeID:   m.left.fact.ScopeID,
		Confidence:    *rule.Confidence,
		TruthLevel:    r.decisionTruth(m),
		CompetingWith: m.competing,
	}
	if m.right != nil {
		d.RightFactID = m.right.ID
		d.RightScopeID = m.right.ScopeID
	}
	d.ID = stableID("decision", []string{
		r.p.Metadata.Name, rule.Name, m.left.rule, m.left.fact.ScopeID, m.left.fact.ID,
		strconv.Itoa(m.left.ord), d.RightFactID,
	})
	d.MatchedRules = []string{left.Name}
	if match.Kind == pack.RuleKindMatch {
		if match.Index != "" {
			d.MatchedRules = append(d.MatchedRules, r.indexes[match.Index].sources...)
		}
		for _, j := range match.Joins {
			d.MatchedRules = append(d.MatchedRules, r.indexes[j.Index].sources...)
		}
	} else {
		d.MatchedRules = append(d.MatchedRules, match.Items)
	}
	d.MatchedRules = append(d.MatchedRules, match.Name, rule.Name)
	c := &candidate{d: d, rule: rule, match: m, scope: decisionEnv(m)}

	switch {
	case !m.matched():
		d.State, d.Reason = m.state, m.reason
		d.Confidence = 0
	case hasStaleFact(m):
		d.State, d.Reason = model.CandidateStateStale, ReasonStaleEvidence
	default:
		r.judgePredicate(c)
	}
	return c
}

func hasStaleFact(m matchRecord) bool {
	if m.left.fact.Stale || (m.right != nil && m.right.Stale) {
		return true
	}
	for _, f := range m.joins {
		if f != nil && f.Stale {
			return true
		}
	}
	for _, f := range m.extras {
		if f != nil && f.Stale {
			return true
		}
	}
	return false
}

func (r *run) judgePredicate(c *candidate) {
	d, rule := c.d, c.rule
	switch evalPredicate(*rule.When, c.scope, r.rc) {
	case triTrue:
		// Proven: fall through to the confidence gate below.
	case triFalse:
		d.State, d.Reason = model.CandidateStateRejected, ReasonPredicateFalse
		return
	case triUnknown:
		d.State, d.Reason = model.CandidateStateMissingEvidence, ReasonPredicateUnknown
		return
	}
	if *rule.Confidence < *rule.MinConfidence {
		if pm := rule.ProvisionalMinConfidence; pm != nil && *rule.Confidence >= *pm {
			d.State, d.Reason = model.CandidateStateProvisional, ReasonBelowThreshold
			return
		}
		d.State, d.Reason = model.CandidateStateRejected, ReasonLowConfidence
		return
	}
	if rule.GroupBy != nil {
		g, ok := evalExpr(*rule.GroupBy, c.scope, r.rc)
		if !ok {
			d.State, d.Reason = model.CandidateStateMissingEvidence, ReasonGroupUnresolved
			return
		}
		d.GroupKey = g
	}
	// No group_by: the candidate competes with no one and GroupKey stays empty.
	// One-to-many joins (a for_each over several roles) are legitimate and must
	// not abstain.
	d.State, d.Reason = model.CandidateStateAdmitted, ReasonAdmitted
}

// decisionTruth is the strongest truth the decision may carry: never above the
// core ceiling, the pack ceiling, or the weakest evidence tier among the facts
// it used. A fact with no tier counts as the core ceiling.
func (r *run) decisionTruth(m matchRecord) pack.TruthLevel {
	level := pack.WeakerOf(pack.CoreTruthCeiling, r.p.TruthCeiling)
	level = pack.WeakerOf(level, factTier(m.left.fact))
	if m.right != nil {
		level = pack.WeakerOf(level, factTier(m.right))
	}
	for _, f := range m.joins {
		if f != nil {
			level = pack.WeakerOf(level, factTier(f))
		}
	}
	for _, f := range m.extras {
		if f != nil {
			level = pack.WeakerOf(level, factTier(f))
		}
	}
	return level
}

func factTier(f *Fact) pack.TruthLevel {
	if f.TruthLevel == "" {
		return pack.CoreTruthCeiling
	}
	return f.TruthLevel
}

// boundCompeting returns at most limit sorted competing IDs excluding self,
// matching lookup's cap so a large tie group on one group_by key cannot
// allocate O(n^2) competitor lists before emitAll enforces limits.max_intents.
func boundCompeting(sortedIDs []string, self string, limit int) []string {
	if limit <= 0 || len(sortedIDs) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(sortedIDs), limit))
	for _, id := range sortedIDs {
		if id == self {
			continue
		}
		out = append(out, id)
		if len(out) == limit {
			break
		}
	}
	return out
}

// resolveTies settles admitted candidates that compete for one subject. It never
// breaks a tie by identifier or any other arbitrary order: equal top confidence
// abstains. CompetingWith is capped at limits.max_matches just like lookup.
func (r *run) resolveTies(group []*candidate) {
	if len(group) < 2 {
		return
	}
	limit := r.p.Limits.MaxMatches
	ids := make([]string, len(group))
	for i, c := range group {
		ids[i] = c.d.ID
	}
	slices.Sort(ids)

	if r.p.TiePolicy == pack.TieAbstainOnConflict {
		for _, c := range group {
			c.d.State, c.d.Reason, c.d.CompetingWith = model.CandidateStateConflict, ReasonCompetingAdmitted, boundCompeting(ids, c.d.ID, limit)
		}
		return
	}
	top := 0.0
	for _, c := range group {
		top = max(top, c.d.Confidence)
	}
	var tied []string
	for _, c := range group {
		if c.d.Confidence == top {
			tied = append(tied, c.d.ID)
		}
	}
	slices.Sort(tied)
	boundedTied := boundCompeting(tied, "", limit)
	for _, c := range group {
		switch {
		case c.d.Confidence < top:
			c.d.State, c.d.Reason, c.d.CompetingWith = model.CandidateStateSuperseded, ReasonOutranked, slices.Clone(boundedTied)
		case len(tied) > 1:
			c.d.State, c.d.Reason = model.CandidateStateAmbiguous, ReasonTiedConfidence
			c.d.CompetingWith = boundCompeting(tied, c.d.ID, limit)
		}
	}
}
