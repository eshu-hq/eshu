// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// tri is a three-valued truth: a condition can be proven true, proven false, or
// unknown because evidence is missing or unparseable. Unknown never admits.
type tri int

const (
	triFalse tri = iota
	triUnknown
	triTrue
)

func fromBool(b bool) tri {
	if b {
		return triTrue
	}
	return triFalse
}

func (t tri) not() tri { return triTrue - t }

// allOf is Kleene conjunction: a proven false wins over unknown.
func allOf(values []tri) tri {
	out := triTrue
	for _, v := range values {
		if v == triFalse {
			return triFalse
		}
		if v == triUnknown {
			out = triUnknown
		}
	}
	return out
}

// anyOf is Kleene disjunction: a proven true wins over unknown.
func anyOf(values []tri) tri {
	out := triFalse
	for _, v := range values {
		if v == triTrue {
			return triTrue
		}
		if v == triUnknown {
			out = triUnknown
		}
	}
	return out
}

// evalPredicate evaluates a predicate tree. Every operand that cannot be
// resolved or parsed yields unknown, so a rollup can only report a positive
// when every contributing element was proven.
func evalPredicate(pr pack.Predicate, e env, rc regexCache) tri {
	switch pr.Op {
	case pack.PredEquals, pack.PredNotEquals:
		l, lok := evalExpr(*pr.Left, e, rc)
		r, rok := evalExpr(*pr.Right, e, rc)
		if !lok || !rok {
			return triUnknown
		}
		return fromBool((l == r) == (pr.Op == pack.PredEquals))
	case pack.PredIn:
		l, ok := evalExpr(*pr.Left, e, rc)
		if !ok {
			return triUnknown
		}
		return fromBool(slices.Contains(pr.Values, l))
	case pack.PredExists:
		// Presence keeps its three outcomes through normalizers and coalesce:
		// proven absence is false, an unreadable path or unparseable value is
		// unknown, so not(exists(...)) can never admit on corrupt evidence.
		_, state := evalPresence(*pr.Left, e, rc)
		return state
	case pack.PredIsTrue:
		l, ok := evalExpr(*pr.Left, e, rc)
		switch {
		case !ok:
			return triUnknown
		case l == "true":
			return triTrue
		case l == "false":
			return triFalse
		default:
			return triUnknown // unparseable boolean: never claim either way
		}
	case pack.PredAllOf, pack.PredAnyOf:
		vals := make([]tri, len(pr.Of))
		for i, child := range pr.Of {
			vals[i] = evalPredicate(child, e, rc)
		}
		if pr.Op == pack.PredAllOf {
			return allOf(vals)
		}
		return anyOf(vals)
	case pack.PredNot:
		return evalPredicate(pr.Of[0], e, rc).not()
	case pack.PredAggregate:
		return evalAggregate(pr, e, rc)
	case pack.PredListEmpty:
		raw, status := resolveListRef(e, pr.Over)
		switch status {
		case refUnreadable:
			return triUnknown
		case refAbsent:
			return triTrue
		case refPresent:
			list, isList := asList(raw)
			if !isList {
				return triUnknown
			}
			return fromBool(len(list) == 0)
		}
		return triUnknown
	}
	return triUnknown
}

// evalAggregate folds the element predicate over a list. It fails closed: a
// missing, non-list, empty, or over-bound list is unknown, because an empty
// rollup would otherwise report "all compliant" with no evidence at all.
func evalAggregate(pr pack.Predicate, e env, rc regexCache) tri {
	raw, ok := resolve(e, pr.Over)
	if !ok {
		return triUnknown
	}
	list, ok := asList(raw)
	if !ok || len(list) == 0 || len(list) > pr.Max {
		return triUnknown
	}
	vals := make([]tri, len(list))
	for i, element := range list {
		vals[i] = evalPredicate(pr.Of[0], e.with(pr.As, element), rc)
	}
	switch pr.Mode {
	case pack.AggregateAll:
		return allOf(vals)
	case pack.AggregateAny:
		return anyOf(vals)
	default: // none
		return anyOf(vals).not()
	}
}
