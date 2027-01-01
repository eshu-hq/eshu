// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

// APIVersion is the only api_version value this package accepts.
const APIVersion = "correlation-pack/v1"

// RuleKind names one of the five deterministic rule primitives.
type RuleKind string

// Rule kinds, executed in this pipeline order: extract_key, match, rollup,
// admit, derive, explain.
const (
	RuleKindExtractKey RuleKind = "extract_key"
	RuleKindMatch      RuleKind = "match"
	RuleKindRollup     RuleKind = "rollup"
	RuleKindAdmit      RuleKind = "admit"
	RuleKindDerive     RuleKind = "derive"
	RuleKindExplain    RuleKind = "explain"
)

// ScopeMode says whether an index may join facts across scopes.
type ScopeMode string

// Scope modes. same_scope joins only facts that share a ScopeID.
const (
	ScopeSame  ScopeMode = "same_scope"
	ScopeCross ScopeMode = "cross_scope"
)

// ConflictPolicy says what an index does when two facts claim one key.
type ConflictPolicy string

// Conflict policies. first_writer_wins keeps the first fact in sorted
// (ScopeID, ID) order, never input order; mark_ambiguous keeps every claimant
// and lets the match abstain.
const (
	ConflictFirstWriterWins ConflictPolicy = "first_writer_wins"
	ConflictMarkAmbiguous   ConflictPolicy = "mark_ambiguous"
)

// DuplicatePolicy says how two graph intents with the same identity collapse
// when valid duplicate facts would otherwise abort the scope.
type DuplicatePolicy string

// Duplicate policies. Empty keeps ErrIntentCollision.
const (
	DuplicateFirstWriterWins   DuplicatePolicy = "first_writer_wins"
	DuplicateLastWriterWins    DuplicatePolicy = "last_writer_wins"
	DuplicateMaxSourceOrderKey DuplicatePolicy = "max_source_order_key"
)

// TiePolicy says how competing admitted candidates for one subject resolve.
type TiePolicy string

// Tie policies. Neither policy ever breaks a tie by identifier order.
const (
	// TieAbstainAmbiguous lets a strictly higher confidence win and marks an
	// equal-confidence top tie ambiguous. It is the default.
	TieAbstainAmbiguous TiePolicy = "abstain_ambiguous"
	// TieAbstainOnConflict marks every competitor conflict, whatever the
	// confidence gap.
	TieAbstainOnConflict TiePolicy = "abstain_on_conflict"
)

// TruthLevel is the evidence-authority scale shared with the query surface.
type TruthLevel string

// Truth levels, strongest first. The strings match apicontract.TruthLevel.
const (
	TruthLevelExact    TruthLevel = "exact"
	TruthLevelDerived  TruthLevel = "derived"
	TruthLevelPartial  TruthLevel = "partial"
	TruthLevelFallback TruthLevel = "fallback"
)

// CoreTruthCeiling is the strongest truth level any declarative pack may emit.
// Exact truth is reserved for authoritative core evidence; a pack can neither
// declare it nor reach it through clamping.
const CoreTruthCeiling = TruthLevelDerived

// Rank orders truth levels; a higher rank is stronger. Unknown levels rank -1.
func (l TruthLevel) Rank() int {
	switch l {
	case TruthLevelExact:
		return 3
	case TruthLevelDerived:
		return 2
	case TruthLevelPartial:
		return 1
	case TruthLevelFallback:
		return 0
	default:
		return -1
	}
}

// Valid reports whether l is a known truth level.
func (l TruthLevel) Valid() bool { return l.Rank() >= 0 }

// WeakerOf returns the weaker of two truth levels.
func WeakerOf(a, b TruthLevel) TruthLevel {
	if a.Rank() <= b.Rank() {
		return a
	}
	return b
}

// OutputKind names one graph or finding intent a pack may declare.
type OutputKind string

// Output kinds. admission_decision intents are always emitted by core and are
// not declarable.
const (
	OutputNode           OutputKind = "node"
	OutputEdge           OutputKind = "edge"
	OutputNodeProperties OutputKind = "node_properties"
	OutputFinding        OutputKind = "finding"
)

// NormalizerOp names one member of the closed normalizer set.
type NormalizerOp string

// Normalizers applied after an expression source. coalesce and stable_id are
// expression sources (see Expr), not chain steps.
const (
	NormTrim          NormalizerOp = "trim"
	NormLower         NormalizerOp = "lower"
	NormUpper         NormalizerOp = "upper"
	NormARNTail       NormalizerOp = "arn_tail"
	NormStripPrefix   NormalizerOp = "strip_prefix"
	NormStripSuffix   NormalizerOp = "strip_suffix"
	NormRegexExtract  NormalizerOp = "regex_extract"
	NormCIDRCanonical NormalizerOp = "cidr_canonical"
	NormPortToken     NormalizerOp = "port_token"
)

// PredicateOp names one predicate operator.
type PredicateOp string

// Predicate operators. All are three-valued: an operand that is missing or
// cannot be parsed makes the result unknown, and unknown never admits.
const (
	PredEquals    PredicateOp = "equals"
	PredNotEquals PredicateOp = "not_equals"
	PredIn        PredicateOp = "in"
	PredExists    PredicateOp = "exists"
	PredIsTrue    PredicateOp = "is_true"
	PredAllOf     PredicateOp = "all_of"
	PredAnyOf     PredicateOp = "any_of"
	PredNot       PredicateOp = "not"
	PredAggregate PredicateOp = "aggregate"
	PredListEmpty PredicateOp = "list_empty"
)

// AggregateMode folds an element predicate over a list.
type AggregateMode string

// Aggregate modes.
const (
	AggregateAll  AggregateMode = "all"
	AggregateAny  AggregateMode = "any"
	AggregateNone AggregateMode = "none"
)
