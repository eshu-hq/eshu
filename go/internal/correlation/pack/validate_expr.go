// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
)

var (
	identRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	// segmentRE allows the mixed case and dashes real attribute and tag names use.
	segmentRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
)

// roots is the set of names a reference may start with in one context.
type roots map[string]struct{}

func (r roots) with(names ...string) roots {
	out := make(roots, len(r))
	for k := range r {
		out[k] = struct{}{}
	}
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

func checkRef(ref string, allowed roots) error {
	segments := strings.Split(ref, ".")
	if len(segments) > HardMaxRefSegments {
		return fmt.Errorf("ref %q has more than %d segments", ref, HardMaxRefSegments)
	}
	for _, s := range segments {
		if !segmentRE.MatchString(s) {
			return fmt.Errorf("ref %q has an invalid segment %q", ref, s)
		}
	}
	if _, ok := allowed[segments[0]]; !ok {
		return fmt.Errorf("ref %q starts with %q, which is not in scope here", ref, segments[0])
	}
	return nil
}

func checkText(what, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must not be blank", what)
	}
	if len(value) > HardMaxTextLength {
		return fmt.Errorf("%s is longer than %d bytes", what, HardMaxTextLength)
	}
	return nil
}

// exprCost counts the nodes one expression evaluates: itself, its coalesce or
// concat branches, its stable_id parts/fields, and its normalizer steps.
func exprCost(e Expr) int {
	cost := 1 + len(e.Normalize)
	for _, c := range e.Coalesce {
		cost += exprCost(c)
	}
	for _, c := range e.Concat {
		cost += exprCost(c)
	}
	if e.StableID != nil {
		for _, part := range e.StableID.Parts {
			cost += exprCost(part)
		}
		for _, field := range e.StableID.Fields {
			cost += exprCost(field)
		}
	}
	return cost
}

// predicateCost counts the evaluations one predicate costs per candidate. An
// aggregate runs its element predicate up to Max times, so nesting multiplies.
// The result saturates so a hostile pack cannot overflow the counter.
func predicateCost(pr Predicate) int {
	const saturate = 1 << 30
	cost := 1
	for _, x := range []*Expr{pr.Left, pr.Right} {
		if x != nil {
			cost += exprCost(*x)
		}
	}
	for _, child := range pr.Of {
		inner := predicateCost(child)
		if pr.Op == PredAggregate {
			inner = min(saturate, inner*max(pr.Max, 1))
		}
		cost = min(saturate, cost+inner)
	}
	return cost
}

// validateExpr checks one expression. depth starts at 1 for a top-level Expr
// and every nested Expr adds one; maxDepth is the pack's expression bound.
func validateExpr(e Expr, allowed roots, depth, maxDepth int) error {
	if depth > maxDepth {
		return fmt.Errorf("expression nests deeper than max_expression_depth %d", maxDepth)
	}
	if depth == 1 {
		if cost := exprCost(e); cost > HardMaxExprCost {
			return fmt.Errorf("expression has %d nodes, at most %d are allowed", cost, HardMaxExprCost)
		}
	}
	sources := 0
	if e.Ref != "" {
		sources++
		if err := checkRef(e.Ref, allowed); err != nil {
			return err
		}
	}
	if e.Literal != nil {
		sources++
		if len(*e.Literal) > HardMaxTextLength {
			return fmt.Errorf("literal is longer than %d bytes", HardMaxTextLength)
		}
	}
	if len(e.Coalesce) > 0 {
		sources++
		if len(e.Coalesce) > HardMaxFanIn {
			return fmt.Errorf("coalesce has more than %d branches", HardMaxFanIn)
		}
		for _, c := range e.Coalesce {
			if err := validateExpr(c, allowed, depth+1, maxDepth); err != nil {
				return err
			}
		}
	}
	if len(e.Concat) > 0 {
		sources++
		if len(e.Concat) > HardMaxFanIn {
			return fmt.Errorf("concat has more than %d parts", HardMaxFanIn)
		}
		for _, c := range e.Concat {
			if err := validateExpr(c, allowed, depth+1, maxDepth); err != nil {
				return err
			}
		}
	}
	if e.JoinList != "" {
		sources++
		if err := checkRef(e.JoinList, allowed); err != nil {
			return err
		}
	}
	if e.MapKV != "" {
		sources++
		if err := checkRef(e.MapKV, allowed); err != nil {
			return err
		}
	}
	if e.StableID != nil {
		sources++
		if err := checkText("stable_id namespace", e.StableID.Namespace); err != nil {
			return err
		}
		hasParts, hasFields := len(e.StableID.Parts) > 0, len(e.StableID.Fields) > 0
		if hasParts == hasFields {
			return fmt.Errorf("stable_id must set exactly one of parts or fields")
		}
		if hasParts {
			if len(e.StableID.Parts) > HardMaxFanIn {
				return fmt.Errorf("stable_id needs 1..%d parts, has %d", HardMaxFanIn, len(e.StableID.Parts))
			}
			for _, part := range e.StableID.Parts {
				if err := validateExpr(part, allowed, depth+1, maxDepth); err != nil {
					return err
				}
			}
		} else {
			if len(e.StableID.Fields) > HardMaxFanIn {
				return fmt.Errorf("stable_id needs 1..%d fields, has %d", HardMaxFanIn, len(e.StableID.Fields))
			}
			for name, field := range e.StableID.Fields {
				if err := checkIdent("stable_id field", name); err != nil {
					return err
				}
				if err := validateExpr(field, allowed, depth+1, maxDepth); err != nil {
					return fmt.Errorf("stable_id field %q: %w", name, err)
				}
			}
		}
	}
	if sources != 1 {
		return fmt.Errorf("expression must set exactly one of ref, literal, coalesce, concat, stable_id, join_list, map_kv (set %d)", sources)
	}
	if len(e.Normalize) > HardMaxFanIn {
		return fmt.Errorf("normalize chain is longer than %d steps", HardMaxFanIn)
	}
	for _, n := range e.Normalize {
		if err := validateNormalizer(n); err != nil {
			return err
		}
	}
	return nil
}

func validateNormalizer(n Normalizer) error {
	switch n.Op {
	case NormTrim, NormLower, NormUpper, NormARNTail, NormCIDRCanonical, NormPortToken:
		if n.Arg != "" || n.Pattern != "" || n.Group != 0 {
			return fmt.Errorf("normalizer %q takes no arguments", n.Op)
		}
	case NormStripPrefix, NormStripSuffix:
		if n.Pattern != "" || n.Group != 0 {
			return fmt.Errorf("normalizer %q takes only arg", n.Op)
		}
		return checkText(string(n.Op)+" arg", n.Arg)
	case NormRegexExtract:
		if n.Arg != "" {
			return fmt.Errorf("normalizer %q takes pattern and group, not arg", n.Op)
		}
		return CheckAnchoredRE2(n.Pattern, n.Group)
	default:
		return fmt.Errorf("unknown normalizer %q", n.Op)
	}
	return nil
}

// CheckAnchoredRE2 verifies pattern is a valid RE2 expression that is anchored
// at both ends of the whole input (^...$ at the top level, not inside an
// alternation) and that group names a capture group it contains. Go's regexp
// package is RE2, so a compile failure covers every non-RE2 construct such as
// backreferences and lookaround.
func CheckAnchoredRE2(pattern string, group int) error {
	if pattern == "" {
		return fmt.Errorf("regex pattern must not be blank")
	}
	if len(pattern) > HardMaxRegexLength {
		return fmt.Errorf("regex pattern is longer than %d bytes", HardMaxRegexLength)
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return fmt.Errorf("regex %q is not valid RE2: %w", pattern, err)
	}
	if parsed.Op != syntax.OpConcat || len(parsed.Sub) < 2 ||
		parsed.Sub[0].Op != syntax.OpBeginText || parsed.Sub[len(parsed.Sub)-1].Op != syntax.OpEndText {
		return fmt.Errorf("regex %q must be anchored: start with ^ and end with $ around the whole pattern", pattern)
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("regex %q is not valid RE2: %w", pattern, err)
	}
	if group < 0 || group > compiled.NumSubexp() {
		return fmt.Errorf("regex %q has %d groups, group %d is out of range", pattern, compiled.NumSubexp(), group)
	}
	return nil
}

// validatePredicate checks one predicate tree. depth counts nesting the same
// way validateExpr does, so a predicate and the expressions inside it share one
// bound.
func validatePredicate(pr Predicate, allowed roots, depth int, lim Limits) error {
	if depth > lim.MaxExpressionDepth {
		return fmt.Errorf("predicate nests deeper than max_expression_depth %d", lim.MaxExpressionDepth)
	}
	if depth == 1 {
		if cost := predicateCost(pr); cost > HardMaxPredicateCost {
			return fmt.Errorf("predicate costs %d evaluations per candidate, at most %d are allowed", cost, HardMaxPredicateCost)
		}
	}
	expr := func(e *Expr, name string) error {
		if e == nil {
			return fmt.Errorf("predicate %q requires %s", pr.Op, name)
		}
		return validateExpr(*e, allowed, depth+1, lim.MaxExpressionDepth)
	}
	noLeaf := pr.Left == nil && pr.Right == nil && len(pr.Values) == 0
	noAgg := pr.Over == "" && pr.As == "" && pr.Mode == "" && pr.Max == 0
	switch pr.Op {
	case PredEquals, PredNotEquals:
		if len(pr.Values) > 0 || len(pr.Of) > 0 || !noAgg {
			return fmt.Errorf("predicate %q takes only left and right", pr.Op)
		}
		if err := expr(pr.Left, "left"); err != nil {
			return err
		}
		return expr(pr.Right, "right")
	case PredIn:
		if pr.Right != nil || len(pr.Of) > 0 || !noAgg {
			return fmt.Errorf("predicate %q takes only left and values", pr.Op)
		}
		if n := len(pr.Values); n == 0 || n > HardMaxFanIn {
			return fmt.Errorf("predicate in needs 1..%d values, has %d", HardMaxFanIn, n)
		}
		for _, v := range pr.Values {
			if err := checkText("in value", v); err != nil {
				return err
			}
		}
		return expr(pr.Left, "left")
	case PredExists, PredIsTrue:
		if pr.Right != nil || len(pr.Values) > 0 || len(pr.Of) > 0 || !noAgg {
			return fmt.Errorf("predicate %q takes only left", pr.Op)
		}
		return expr(pr.Left, "left")
	case PredAllOf, PredAnyOf, PredNot:
		if !noLeaf || !noAgg {
			return fmt.Errorf("predicate %q takes only of", pr.Op)
		}
		n := len(pr.Of)
		if n == 0 || n > HardMaxFanIn || (pr.Op == PredNot && n != 1) {
			return fmt.Errorf("predicate %q has an invalid number of children (%d)", pr.Op, n)
		}
		for _, child := range pr.Of {
			if err := validatePredicate(child, allowed, depth+1, lim); err != nil {
				return err
			}
		}
		return nil
	case PredAggregate:
		if !noLeaf {
			return fmt.Errorf("predicate aggregate takes over, as, mode, max, of")
		}
		if err := checkRef(pr.Over, allowed); err != nil {
			return err
		}
		if !identRE.MatchString(pr.As) {
			return fmt.Errorf("aggregate as %q is not a valid name", pr.As)
		}
		if _, clash := allowed[pr.As]; clash {
			return fmt.Errorf("aggregate as %q shadows a name already in scope", pr.As)
		}
		switch pr.Mode {
		case AggregateAll, AggregateAny, AggregateNone:
		default:
			return fmt.Errorf("unknown aggregate mode %q", pr.Mode)
		}
		if pr.Max < 1 || pr.Max > lim.MaxForEach {
			return fmt.Errorf("aggregate max must be within [1,%d]", lim.MaxForEach)
		}
		if len(pr.Of) != 1 {
			return fmt.Errorf("aggregate needs exactly one element predicate in of")
		}
		return validatePredicate(pr.Of[0], allowed.with(pr.As), depth+1, lim)
	case PredListEmpty:
		if !noLeaf || len(pr.Of) > 0 || pr.As != "" || pr.Mode != "" || pr.Max != 0 {
			return fmt.Errorf("predicate %q takes only over", pr.Op)
		}
		if pr.Over == "" {
			return fmt.Errorf("predicate %q requires over", pr.Op)
		}
		return checkRef(pr.Over, allowed)
	default:
		return fmt.Errorf("unknown predicate op %q", pr.Op)
	}
}
