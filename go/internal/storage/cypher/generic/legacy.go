// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import "errors"

// ErrAdoptRequiresRulePack reports a spec that asks to adopt legacy
// (rule_pack IS NULL) rows without naming the rule_pack that adopts them.
// Without a rule_pack the widened fence would match every NULL row.
var ErrAdoptRequiresRulePack = errors.New("generic writer: legacy owner adoption requires a non-empty rule_pack")

// requireAdoptRulePack fails closed when adoption is requested with a blank
// rule_pack.
func requireAdoptRulePack(adopt bool, rulePack string) error {
	if adopt && rulePack == "" {
		return ErrAdoptRequiresRulePack
	}
	return nil
}

// rulePackFence returns the retract WHERE conjunct that fences rows to this
// writer's rule_pack, stored in prop. By default the fence is strict
// (prop = $rule_pack), so a row another writer stamped, or a legacy row with
// no rule_pack, is never deleted or stripped.
//
// adoptLegacy widens the fence to also match legacy rows whose rule_pack is
// NULL. Only a caller that is the declared successor of a retired writer with
// the same evidence_source may set it: evidence_source alone does not name a
// single owner, because any pack may choose any evidence_source. The widened
// form stays a single conjunct (no OR) so retract WHERE blocks remain
// conjunctive, as the conformance retract-fence check requires.
func rulePackFence(prop string, adoptLegacy bool) string {
	if adoptLegacy {
		return rulePackAdoptPredicate(prop)
	}
	return prop + " = $rule_pack"
}

// rulePackAdoptPredicate matches this writer's rule_pack or a legacy row that
// never stamped one. It equals (prop = $rule_pack OR prop IS NULL) whenever
// $rule_pack is non-null, which callers guarantee by rejecting a blank
// RulePack when adoption is requested.
func rulePackAdoptPredicate(prop string) string {
	return "coalesce(" + prop + ", $rule_pack) = $rule_pack"
}

// rulePackRetractClause is rulePackFence for a node or relationship alias
// whose rule_pack lives in alias.rule_pack.
func rulePackRetractClause(alias string, adoptLegacy bool) string {
	return rulePackFence(alias+"."+PropRulePack, adoptLegacy)
}
