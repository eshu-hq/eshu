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

// record is one keyed fact produced by an extract_key rule. A for_each rule
// yields one record per list element; ord is the element position so two
// elements with the same key still get distinct decision identities.
type record struct {
	rule    string
	fact    *Fact
	key     string
	ord     int
	varName string
	elem    any
	problem string
}

// matchRecord is the outcome of one match or rollup rule for one left record.
type matchRecord struct {
	rule       string
	left       record
	right      *Fact
	joins      map[string]*Fact
	joinStatus map[string]string
	rollup     map[string]any
	extras     []*Fact
	state      model.CandidateState // admitted here means "matched"; refined later
	reason     string
	competing  []string
}

// matched reports whether the join produced exactly one usable right side (or
// is a unary match with none).
func (m matchRecord) matched() bool { return m.reason == "" }

type bucket struct {
	facts []*Fact
}

type indexData struct {
	policy  pack.ConflictPolicy
	scoped  bool
	buckets map[string]*bucket
	sources []string
}

func bucketKey(scoped bool, scope, key string) string {
	if scoped {
		return scope + "\x00" + key
	}
	return key
}

func factEnvValue(f *Fact) map[string]any {
	attrs := f.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	return map[string]any{"id": f.ID, "scope_id": f.ScopeID, "kind": f.Kind, "attributes": attrs}
}

// extract runs one extract_key rule over the facts of its input kind. Facts are
// already in sorted order, so output order is deterministic. Every extract rule
// is bounded by maxTotalRecords (pack.HardMaxRecords across the run, returning
// ErrInputLimit), and rules that feed at least one admit rule are additionally
// bounded by maxIntentRecords (remaining limits.max_intents budget, returning
// ErrIntentLimit) before materializing excess records.
func (r *run) extract(rule pack.Rule, maxIntentRecords, maxTotalRecords int) ([]record, error) {
	checkCap := func(nextCount int) error {
		if maxIntentRecords >= 0 && nextCount > maxIntentRecords {
			return fmt.Errorf("%w: pack allows %d intents", ErrIntentLimit, r.p.Limits.MaxIntents)
		}
		if nextCount > maxTotalRecords {
			return fmt.Errorf("%w: extracted records exceed hard cap %d", ErrInputLimit, pack.HardMaxRecords)
		}
		return nil
	}
	in := r.inputs[rule.Input]
	var out []record
	for i := range r.facts {
		f := &r.facts[i]
		if f.Kind != in.FactKind {
			continue
		}
		if r.targetScope != "" && in.Scope == pack.ScopeSame && f.ScopeID != r.targetScope {
			continue
		}
		base := env{"fact": factEnvValue(f)}
		if rule.When != nil && evalPredicate(*rule.When, base, r.rc) != triTrue {
			continue
		}
		if rule.ForEach == nil {
			if err := checkCap(len(out) + 1); err != nil {
				return nil, err
			}
			out = append(out, r.keyRecord(rule, f, base, 0, "", nil))
			continue
		}
		fe := rule.ForEach
		raw, ok := resolve(base, fe.Path)
		list, isList := asList(raw)
		switch {
		case !ok || !isList:
			if err := checkCap(len(out) + 1); err != nil {
				return nil, err
			}
			out = append(out, record{rule: rule.Name, fact: f, problem: ReasonKeyUnresolved})
		case len(list) > min(fe.Max, r.p.Limits.MaxForEach):
			if err := checkCap(len(out) + 1); err != nil {
				return nil, err
			}
			out = append(out, record{rule: rule.Name, fact: f, problem: ReasonForEachOverflow})
		default:
			if err := checkCap(len(out) + len(list)); err != nil {
				return nil, err
			}
			for ord, elem := range list {
				base[fe.As] = elem
				out = append(out, r.keyRecord(rule, f, base, ord, fe.As, elem))
			}
		}
	}
	return out, nil
}

func (r *run) keyRecord(rule pack.Rule, f *Fact, e env, ord int, name string, elem any) record {
	rec := record{rule: rule.Name, fact: f, ord: ord, varName: name, elem: elem}
	key, ok := evalExpr(*rule.Key, e, r.rc)
	if !ok {
		rec.problem = ReasonKeyUnresolved
		return rec
	}
	rec.key = key
	return rec
}

// buildIndex buckets the resolved records of the index's source rule(s).
// Each bucket is unique by *Fact and ordered by (ScopeID, ID) so
// first_writer_wins picks the same winner for every input order.
func (r *run) buildIndex(ix pack.Index) *indexData {
	sourceRules := ix.Rules
	if len(sourceRules) == 0 {
		sourceRules = []string{ix.Rule}
	}
	firstSrc := r.rules[sourceRules[0]]
	data := &indexData{
		policy:  ix.ConflictPolicy,
		scoped:  r.inputs[firstSrc.Input].Scope == pack.ScopeSame,
		buckets: map[string]*bucket{},
		sources: slices.Clone(sourceRules),
	}
	for _, srcRule := range sourceRules {
		for _, rec := range r.records[srcRule] {
			if rec.problem != "" {
				continue
			}
			k := bucketKey(data.scoped, rec.fact.ScopeID, rec.key)
			b := data.buckets[k]
			if b == nil {
				b = &bucket{}
				data.buckets[k] = b
			}
			if len(b.facts) == 0 || b.facts[len(b.facts)-1] != rec.fact {
				b.facts = append(b.facts, rec.fact)
			}
		}
	}
	if len(sourceRules) > 1 {
		for _, b := range data.buckets {
			if len(b.facts) > 1 {
				slices.SortFunc(b.facts, func(a, b *Fact) int {
					return cmp.Or(cmp.Compare(a.ScopeID, b.ScopeID), cmp.Compare(a.ID, b.ID))
				})
				b.facts = slices.Compact(b.facts)
			}
		}
	}
	return data
}

// match runs one match rule: each left record looks up its key in the index
// and then runs any chained Joins in declaration order.
func (r *run) match(rule pack.Rule) []matchRecord {
	var data *indexData
	if rule.Index != "" {
		data = r.indexes[rule.Index]
	}
	var out []matchRecord
	for _, left := range r.records[rule.Left] {
		m := matchRecord{rule: rule.Name, left: left, state: model.CandidateStateAdmitted}
		switch {
		case left.problem == ReasonForEachOverflow:
			// Over-bound evidence is a conflict like max_matches, not absent evidence.
			m.state, m.reason = model.CandidateStateConflict, left.problem
		case left.problem != "":
			m.state, m.reason = model.CandidateStateMissingEvidence, left.problem
		default:
			if data != nil {
				r.lookup(&m, data, *rule.MaxMatches)
			}
			if m.matched() && len(rule.Joins) > 0 {
				r.applyJoins(&m, rule.Joins)
			}
		}
		out = append(out, m)
	}
	return out
}

func (r *run) applyJoins(m *matchRecord, joins []pack.JoinSpec) {
	m.joins = make(map[string]*Fact, len(joins))
	m.joinStatus = make(map[string]string, len(joins))
	for _, j := range joins {
		k, ok := evalExpr(*j.Key, decisionEnv(*m), r.rc)
		if !ok {
			m.joinStatus[j.As] = ReasonKeyUnresolved
			if !j.Optional {
				m.state, m.reason = model.CandidateStateMissingEvidence, ReasonKeyUnresolved
				return
			}
			continue
		}
		fact, state, reason, competing := r.lookupKey(r.indexes[j.Index], m.left.fact.ScopeID, k, *j.MaxMatches)
		if reason == "" {
			m.joins[j.As] = fact
			m.joinStatus[j.As] = "matched"
			continue
		}
		m.joinStatus[j.As] = reason
		if !j.Optional {
			m.state, m.reason, m.competing = state, reason, competing
			return
		}
	}
}

func (r *run) lookup(m *matchRecord, data *indexData, maxMatches int) {
	fact, state, reason, competing := r.lookupKey(data, m.left.fact.ScopeID, m.left.key, maxMatches)
	if reason == "" {
		m.right = fact
		return
	}
	m.state, m.reason, m.competing = state, reason, competing
}

func (r *run) lookupKey(data *indexData, scopeID, key string, maxMatches int) (*Fact, model.CandidateState, string, []string) {
	b := data.buckets[bucketKey(data.scoped, scopeID, key)]
	switch {
	case b == nil || len(b.facts) == 0:
		return nil, model.CandidateStateMissingEvidence, ReasonNoMatch, nil
	case len(b.facts) == 1:
		return b.facts[0], model.CandidateStateAdmitted, "", nil
	case data.policy == pack.ConflictFirstWriterWins:
		r.stats.Shadowed += len(b.facts) - 1
		return b.facts[0], model.CandidateStateAdmitted, "", nil
	case len(b.facts) <= maxMatches:
		return nil, model.CandidateStateAmbiguous, ReasonIndexAmbiguous, factIDs(b.facts)
	default:
		return nil, model.CandidateStateConflict, ReasonMaxMatches, factIDs(b.facts[:maxMatches])
	}
}

func factIDs(facts []*Fact) []string {
	ids := make([]string, len(facts))
	for i, f := range facts {
		ids[i] = f.ID
	}
	return ids
}
