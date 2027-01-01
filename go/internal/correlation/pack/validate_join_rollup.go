// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"errors"
	"fmt"
	"slices"
)

func (v *validator) matchRule(r Rule) error {
	lim := v.p.Limits
	if err := onlyFields(r, "left", "index", "max_matches", "joins"); err != nil {
		return err
	}
	left, ok := v.rules[r.Left]
	if !ok || left.Kind != RuleKindExtractKey {
		return fmt.Errorf("left must name an extract_key rule, got %q", r.Left)
	}
	if r.Index != "" {
		if _, ok := v.indexes[r.Index]; !ok {
			return fmt.Errorf("unknown index %q", r.Index)
		}
	}
	if r.MaxMatches == nil {
		return errors.New("max_matches is required")
	}
	bound := min(lim.MaxMatches, HardMaxMatches)
	if *r.MaxMatches < 1 || *r.MaxMatches > bound {
		return fmt.Errorf("max_matches must be within [1,%d], got %d", bound, *r.MaxMatches)
	}
	if len(r.Joins) > HardMaxFanIn {
		return fmt.Errorf("match has more than %d joins", HardMaxFanIn)
	}
	scope := roots{"left": {}, "key": {}}
	if r.Index != "" {
		scope["right"] = struct{}{}
	}
	if left.ForEach != nil {
		scope[left.ForEach.As] = struct{}{}
	}
	for i, j := range r.Joins {
		if err := checkIdent("join as", j.As); err != nil {
			return fmt.Errorf("joins[%d]: %w", i, err)
		}
		if slices.Contains([]string{"fact", "left", "right", "key", "join_status", "rollup"}, j.As) {
			return fmt.Errorf("joins[%d]: as %q shadows a reserved name", i, j.As)
		}
		if _, dup := scope[j.As]; dup {
			return fmt.Errorf("joins[%d]: duplicate join name %q", i, j.As)
		}
		if _, ok := v.indexes[j.Index]; !ok {
			return fmt.Errorf("joins[%d]: unknown index %q", i, j.Index)
		}
		if j.Key == nil {
			return fmt.Errorf("joins[%d]: key is required", i)
		}
		if err := validateExpr(*j.Key, scope, 1, lim.MaxExpressionDepth); err != nil {
			return fmt.Errorf("joins[%d].key: %w", i, err)
		}
		if j.MaxMatches == nil || *j.MaxMatches < 1 || *j.MaxMatches > bound {
			return fmt.Errorf("joins[%d]: max_matches must be within [1,%d]", i, bound)
		}
		scope = scope.with(j.As)
	}
	return nil
}

func (v *validator) rollup(r Rule) error {
	lim := v.p.Limits
	if err := onlyFields(r, "left", "items", "dedup_key", "classes", "default_class", "default_reason", "collect"); err != nil {
		return err
	}
	if l, ok := v.rules[r.Left]; !ok || l.Kind != RuleKindExtractKey {
		return fmt.Errorf("left must name an extract_key rule, got %q", r.Left)
	}
	itemMatch, ok := v.rules[r.Items]
	if !ok || itemMatch.Kind != RuleKindMatch {
		return fmt.Errorf("items must name a match rule, got %q", r.Items)
	}
	if len(r.Classes) == 0 || len(r.Classes) > HardMaxFanIn {
		return fmt.Errorf("rollup needs 1..%d classes, has %d", HardMaxFanIn, len(r.Classes))
	}
	itemScope := v.matchRoots(itemMatch)
	if r.DedupKey != nil {
		if err := validateExpr(*r.DedupKey, itemScope, 1, lim.MaxExpressionDepth); err != nil {
			return fmt.Errorf("dedup_key: %w", err)
		}
	}
	classNames := map[string]struct{}{}
	for i, c := range r.Classes {
		if err := checkIdent("class name", c.Name); err != nil {
			return fmt.Errorf("classes[%d]: %w", i, err)
		}
		if c.Reason != "" {
			if err := checkText("class reason", c.Reason); err != nil {
				return fmt.Errorf("classes[%d]: %w", i, err)
			}
		}
		if c.When == nil {
			return fmt.Errorf("classes[%d]: when is required", i)
		}
		if err := validatePredicate(*c.When, itemScope, 1, lim); err != nil {
			return fmt.Errorf("classes[%d].when: %w", i, err)
		}
		classNames[c.Name] = struct{}{}
	}
	if r.DefaultClass != "" {
		if err := checkIdent("default_class", r.DefaultClass); err != nil {
			return err
		}
		classNames[r.DefaultClass] = struct{}{}
	}
	if r.DefaultReason != "" {
		if err := checkText("default_reason", r.DefaultReason); err != nil {
			return err
		}
	}
	if len(r.Collect) > HardMaxFanIn {
		return fmt.Errorf("rollup has more than %d collect entries", HardMaxFanIn)
	}
	for name, col := range r.Collect {
		if err := checkIdent("collect name", name); err != nil {
			return err
		}
		if col.Class != "" {
			if _, ok := classNames[col.Class]; !ok {
				return fmt.Errorf("collect %q references unknown class %q", name, col.Class)
			}
		}
		if col.Expr == nil {
			return fmt.Errorf("collect %q requires expr", name)
		}
		if err := validateExpr(*col.Expr, itemScope, 1, lim.MaxExpressionDepth); err != nil {
			return fmt.Errorf("collect %q: %w", name, err)
		}
	}
	return nil
}
