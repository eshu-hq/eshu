// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

// Hard caps. A pack's own Limits may lower these but never raise them, so no
// loaded pack can run unbounded work. Changing a cap is a core contract change.
const (
	HardMaxRules           = 64
	HardMaxMatches         = 16
	HardMaxForEach         = 256
	HardMaxIntents         = 10000
	HardMaxExpressionDepth = 8
	HardMaxInputFacts      = 100000
	// HardMaxRecords (100,000) bounds total extracted records per Evaluate run
	// across all extract_key rules (so a run's total extracted records, not just
	// its input fact count, must fit under that bound, failing closed with
	// ErrInputLimit). This prevents for_each fan-out on index-source or
	// unconsumed rules from multiplying HardMaxInputFacts by HardMaxForEach.
	HardMaxRecords = 100000

	// HardMaxRegexLength bounds one regex_extract pattern.
	HardMaxRegexLength = 256
	// HardMaxInputs, HardMaxIndexes, HardMaxOutputs bound the declaration lists.
	HardMaxInputs  = 16
	HardMaxIndexes = 32
	HardMaxOutputs = 32
	// HardMaxFanIn bounds coalesce branches, stable_id parts, normalizer chains,
	// predicate children, emitted outputs per derive rule, and property maps.
	HardMaxFanIn = 32
	// HardMaxTextLength bounds names, labels, literals, and messages.
	HardMaxTextLength = 512
	// HardMaxRefSegments bounds a dotted reference path.
	HardMaxRefSegments = 8
	// HardMaxExprCost bounds the static node count of one expression, so wide
	// coalesce and stable_id fan-in cannot multiply across nesting levels.
	HardMaxExprCost = 256
	// HardMaxPredicateCost bounds the static evaluation count of one predicate
	// per candidate. An aggregate multiplies its element cost by its max, so
	// nested aggregates are bounded here rather than by per-node caps alone.
	HardMaxPredicateCost = 4096
)

// Normalized returns a copy of p with documented defaults applied: tie_policy
// abstain_ambiguous, truth_ceiling derived, input scope same_scope, and index
// conflict policy mark_ambiguous (the abstaining choice). Digest and Validate
// both work on the normalized copy so an omitted default and an explicit one
// are the same pack.
func (p Pack) Normalized() Pack {
	out := p
	if out.TiePolicy == "" {
		out.TiePolicy = TieAbstainAmbiguous
	}
	if out.TruthCeiling == "" {
		out.TruthCeiling = CoreTruthCeiling
	}
	if len(p.Inputs) > 0 {
		out.Inputs = make([]Input, len(p.Inputs))
		copy(out.Inputs, p.Inputs)
		for i := range out.Inputs {
			if out.Inputs[i].Scope == "" {
				out.Inputs[i].Scope = ScopeSame
			}
		}
	}
	if len(p.Indexes) > 0 {
		out.Indexes = make([]Index, len(p.Indexes))
		copy(out.Indexes, p.Indexes)
		for i := range out.Indexes {
			if out.Indexes[i].ConflictPolicy == "" {
				out.Indexes[i].ConflictPolicy = ConflictMarkAmbiguous
			}
		}
	}
	return out
}
