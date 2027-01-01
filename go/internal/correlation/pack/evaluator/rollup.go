// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// rollup folds 0..N item match records per subject fact into one deterministic
// matchRecord carrying a "rollup" summary map (total, count.<class>,
// first_reason, values.<collect>, value_count.<collect>).
func (r *run) rollup(rule pack.Rule) []matchRecord {
	bySubject := map[string][]matchRecord{}
	for _, item := range r.matches[rule.Items] {
		sk := item.left.fact.ScopeID + "\x00" + item.left.fact.ID
		bySubject[sk] = append(bySubject[sk], item)
	}
	defaultClass := rule.DefaultClass
	if defaultClass == "" {
		defaultClass = "unresolved"
	}
	defaultReason := rule.DefaultReason
	if defaultReason == "" {
		defaultReason = "unclassified"
	}

	out := make([]matchRecord, 0, len(r.records[rule.Left]))
	for _, left := range r.records[rule.Left] {
		m := matchRecord{rule: rule.Name, left: left, state: model.CandidateStateAdmitted}
		switch {
		case left.problem == ReasonForEachOverflow:
			m.state, m.reason = model.CandidateStateConflict, left.problem
			out = append(out, m)
			continue
		case left.problem != "":
			m.state, m.reason = model.CandidateStateMissingEvidence, left.problem
			out = append(out, m)
			continue
		}

		items := bySubject[left.fact.ScopeID+"\x00"+left.fact.ID]
		if overflow := hasForEachOverflow(items); overflow {
			m.state, m.reason = model.CandidateStateConflict, ReasonForEachOverflow
			out = append(out, m)
			continue
		}
		if rule.DedupKey != nil {
			items = r.dedupRollupItems(items, *rule.DedupKey)
		}

		counts := make(map[string]int, len(rule.Classes)+1)
		for _, c := range rule.Classes {
			counts[c.Name] = 0
		}
		counts[defaultClass] = 0
		collected := make(map[string]map[string]struct{}, len(rule.Collect))
		for name := range rule.Collect {
			collected[name] = map[string]struct{}{}
		}
		firstReason := ""

		for _, item := range items {
			m.extras = appendMatchFacts(m.extras, item)
			itemEnv := decisionEnv(item)
			className, reason := defaultClass, defaultReason
			for _, c := range rule.Classes {
				if evalPredicate(*c.When, itemEnv, r.rc) == triTrue {
					className, reason = c.Name, c.Reason
					break
				}
			}
			counts[className]++
			if firstReason == "" && reason != "" {
				firstReason = reason
			}
			for colName, col := range rule.Collect {
				if col.Class != "" && col.Class != className {
					continue
				}
				if val, ok := evalExpr(*col.Expr, itemEnv, r.rc); ok {
					collected[colName][val] = struct{}{}
				}
			}
		}

		countMap := make(map[string]any, len(counts))
		for name, n := range counts {
			countMap[name] = strconv.Itoa(n)
		}
		valuesMap := make(map[string]any, len(collected))
		valueCountMap := make(map[string]any, len(collected))
		for name, set := range collected {
			sorted := slices.Sorted(maps.Keys(set))
			valueCountMap[name] = strconv.Itoa(len(sorted))
			if len(sorted) > 0 {
				valuesMap[name] = strings.Join(sorted, ",")
			}
		}
		rollupMap := map[string]any{
			"total":       strconv.Itoa(len(items)),
			"count":       countMap,
			"values":      valuesMap,
			"value_count": valueCountMap,
		}
		if firstReason != "" {
			rollupMap["first_reason"] = firstReason
		}
		m.rollup = rollupMap
		out = append(out, m)
	}
	return out
}

func hasForEachOverflow(items []matchRecord) bool {
	for _, it := range items {
		if it.left.problem == ReasonForEachOverflow {
			return true
		}
	}
	return false
}

func (r *run) dedupRollupItems(items []matchRecord, keyExpr pack.Expr) []matchRecord {
	type keyedItem struct {
		key  string
		item matchRecord
	}
	keyed := make([]keyedItem, 0, len(items))
	for _, it := range items {
		k, ok := evalExpr(keyExpr, decisionEnv(it), r.rc)
		if !ok {
			continue
		}
		keyed = append(keyed, keyedItem{key: k, item: it})
	}
	slices.SortStableFunc(keyed, func(a, b keyedItem) int { return cmp.Compare(a.key, b.key) })
	out := make([]matchRecord, 0, len(keyed))
	for i, ki := range keyed {
		if i > 0 && keyed[i-1].key == ki.key {
			continue
		}
		out = append(out, ki.item)
	}
	return out
}

func appendMatchFacts(dst []*Fact, m matchRecord) []*Fact {
	if m.right != nil {
		dst = append(dst, m.right)
	}
	for _, f := range m.joins {
		if f != nil {
			dst = append(dst, f)
		}
	}
	return dst
}
