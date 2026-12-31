// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"fmt"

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

// matchRecord is the outcome of one match rule for one left record.
type matchRecord struct {
	rule      string
	left      record
	right     *Fact
	state     model.CandidateState // admitted here means "matched"; refined later
	reason    string
	competing []string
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
	source  string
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

// buildIndex buckets the resolved records of the index's source rule. Records
// arrive in fact order, which Evaluate sorts by (Kind, ScopeID, ID), so every
// bucket is unique and ordered by (ScopeID, ID) and first_writer_wins picks the
// same winner for every input order.
func (r *run) buildIndex(ix pack.Index) *indexData {
	src := r.rules[ix.Rule]
	data := &indexData{
		policy:  ix.ConflictPolicy,
		scoped:  r.inputs[src.Input].Scope == pack.ScopeSame,
		buckets: map[string]*bucket{},
		source:  ix.Rule,
	}
	for _, rec := range r.records[ix.Rule] {
		if rec.problem != "" {
			continue
		}
		k := bucketKey(data.scoped, rec.fact.ScopeID, rec.key)
		b := data.buckets[k]
		if b == nil {
			b = &bucket{}
			data.buckets[k] = b
		}
		// prepareFacts rejects duplicate facts and extract emits each fact's
		// for_each records contiguously, so a repeated *Fact can only match the
		// tail entry. Checking only the tail keeps bucket construction O(k).
		if len(b.facts) == 0 || b.facts[len(b.facts)-1] != rec.fact {
			b.facts = append(b.facts, rec.fact)
		}
	}
	return data
}

// match runs one match rule: each left record looks up its key in the index.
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
		case data == nil:
		default:
			r.lookup(&m, data, *rule.MaxMatches)
		}
		out = append(out, m)
	}
	return out
}

func (r *run) lookup(m *matchRecord, data *indexData, maxMatches int) {
	b := data.buckets[bucketKey(data.scoped, m.left.fact.ScopeID, m.left.key)]
	switch {
	case b == nil || len(b.facts) == 0:
		m.state, m.reason = model.CandidateStateMissingEvidence, ReasonNoMatch
	case len(b.facts) == 1:
		m.right = b.facts[0]
	case data.policy == pack.ConflictFirstWriterWins:
		m.right = b.facts[0]
		r.stats.Shadowed += len(b.facts) - 1
	case len(b.facts) <= maxMatches:
		m.state, m.reason = model.CandidateStateAmbiguous, ReasonIndexAmbiguous
		m.competing = factIDs(b.facts)
	default:
		m.state, m.reason = model.CandidateStateConflict, ReasonMaxMatches
		m.competing = factIDs(b.facts[:maxMatches])
	}
}

func factIDs(facts []*Fact) []string {
	ids := make([]string, len(facts))
	for i, f := range facts {
		ids[i] = f.ID
	}
	return ids
}
