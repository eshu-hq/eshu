// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import sdkpack "github.com/eshu-hq/eshu-sdk/rulepack"

// APIVersion is the only api_version value this package accepts.
const APIVersion = sdkpack.APIVersion

// DigestPrefix prefixes every canonical pack digest.
const DigestPrefix = sdkpack.DigestPrefix

// CoreTruthCeiling is the strongest truth level any declarative pack may emit.
const CoreTruthCeiling = sdkpack.CoreTruthCeiling

// Hard caps enforced by github.com/eshu-hq/eshu-sdk/rulepack.
const (
	HardMaxRules           = sdkpack.HardMaxRules
	HardMaxMatches         = sdkpack.HardMaxMatches
	HardMaxForEach         = sdkpack.HardMaxForEach
	HardMaxIntents         = sdkpack.HardMaxIntents
	HardMaxExpressionDepth = sdkpack.HardMaxExpressionDepth
	HardMaxInputFacts      = sdkpack.HardMaxInputFacts
	HardMaxRecords         = sdkpack.HardMaxRecords
	HardMaxRegexLength     = sdkpack.HardMaxRegexLength
	HardMaxInputs          = sdkpack.HardMaxInputs
	HardMaxIndexes         = sdkpack.HardMaxIndexes
	HardMaxOutputs         = sdkpack.HardMaxOutputs
	HardMaxFanIn           = sdkpack.HardMaxFanIn
	HardMaxTextLength      = sdkpack.HardMaxTextLength
	HardMaxRefSegments     = sdkpack.HardMaxRefSegments
	HardMaxExprCost        = sdkpack.HardMaxExprCost
	HardMaxPredicateCost   = sdkpack.HardMaxPredicateCost
)

// RuleKind names one of the six deterministic rule primitives.
type RuleKind = sdkpack.RuleKind

// ScopeMode says whether an index may join facts across scopes.
type ScopeMode = sdkpack.ScopeMode

// ConflictPolicy says what an index does when two facts claim one key.
type ConflictPolicy = sdkpack.ConflictPolicy

// DuplicatePolicy says how two graph intents with the same identity collapse.
type DuplicatePolicy = sdkpack.DuplicatePolicy

// TiePolicy says how competing admitted candidates for one subject resolve.
type TiePolicy = sdkpack.TiePolicy

// TruthLevel is the evidence-authority scale shared with the query surface.
type TruthLevel = sdkpack.TruthLevel

// OutputKind names one graph or finding intent a pack may declare.
type OutputKind = sdkpack.OutputKind

// NormalizerOp names one member of the closed normalizer set.
type NormalizerOp = sdkpack.NormalizerOp

// PredicateOp names one predicate operator.
type PredicateOp = sdkpack.PredicateOp

// AggregateMode folds an element predicate over a list.
type AggregateMode = sdkpack.AggregateMode

// RollupCollectMode selects how a rollup collect entry reduces resolved item
// values. Empty defaults to RollupCollectUniqueValues.
type RollupCollectMode = sdkpack.RollupCollectMode

// RuleKind constants.
const (
	RuleKindExtractKey = sdkpack.RuleKindExtractKey
	RuleKindMatch      = sdkpack.RuleKindMatch
	RuleKindRollup     = sdkpack.RuleKindRollup
	RuleKindAdmit      = sdkpack.RuleKindAdmit
	RuleKindDerive     = sdkpack.RuleKindDerive
	RuleKindExplain    = sdkpack.RuleKindExplain
)

// ScopeMode constants.
const (
	ScopeSame  = sdkpack.ScopeSame
	ScopeCross = sdkpack.ScopeCross
)

// ConflictPolicy constants.
const (
	ConflictFirstWriterWins = sdkpack.ConflictFirstWriterWins
	ConflictMarkAmbiguous   = sdkpack.ConflictMarkAmbiguous
)

// DuplicatePolicy constants.
const (
	DuplicateFirstWriterWins   = sdkpack.DuplicateFirstWriterWins
	DuplicateLastWriterWins    = sdkpack.DuplicateLastWriterWins
	DuplicateMaxSourceOrderKey = sdkpack.DuplicateMaxSourceOrderKey
)

// TiePolicy constants.
const (
	TieAbstainAmbiguous  = sdkpack.TieAbstainAmbiguous
	TieAbstainOnConflict = sdkpack.TieAbstainOnConflict
)

// TruthLevel constants.
const (
	TruthLevelExact    = sdkpack.TruthLevelExact
	TruthLevelDerived  = sdkpack.TruthLevelDerived
	TruthLevelPartial  = sdkpack.TruthLevelPartial
	TruthLevelFallback = sdkpack.TruthLevelFallback
)

// OutputKind constants.
const (
	OutputNode           = sdkpack.OutputNode
	OutputEdge           = sdkpack.OutputEdge
	OutputNodeProperties = sdkpack.OutputNodeProperties
	OutputFinding        = sdkpack.OutputFinding
)

// NormalizerOp constants.
const (
	NormTrim          = sdkpack.NormTrim
	NormLower         = sdkpack.NormLower
	NormUpper         = sdkpack.NormUpper
	NormARNTail       = sdkpack.NormARNTail
	NormStripPrefix   = sdkpack.NormStripPrefix
	NormStripSuffix   = sdkpack.NormStripSuffix
	NormRegexExtract  = sdkpack.NormRegexExtract
	NormCIDRCanonical = sdkpack.NormCIDRCanonical
	NormPortToken     = sdkpack.NormPortToken
)

// PredicateOp constants.
const (
	PredEquals    = sdkpack.PredEquals
	PredNotEquals = sdkpack.PredNotEquals
	PredIn        = sdkpack.PredIn
	PredExists    = sdkpack.PredExists
	PredIsTrue    = sdkpack.PredIsTrue
	PredAllOf     = sdkpack.PredAllOf
	PredAnyOf     = sdkpack.PredAnyOf
	PredNot       = sdkpack.PredNot
	PredAggregate = sdkpack.PredAggregate
	PredListEmpty = sdkpack.PredListEmpty
)

// AggregateMode constants.
const (
	AggregateAll  = sdkpack.AggregateAll
	AggregateAny  = sdkpack.AggregateAny
	AggregateNone = sdkpack.AggregateNone
)

// RollupCollectMode constants.
const (
	RollupCollectUniqueValues = sdkpack.RollupCollectUniqueValues
	RollupCollectMaxInt       = sdkpack.RollupCollectMaxInt
)

// Pack is one correlation-pack/v1 document.
type Pack = sdkpack.Pack

// Metadata identifies and owns a pack.
type Metadata = sdkpack.Metadata

// Input declares one fact kind a pack reads.
type Input = sdkpack.Input

// Index buckets the keyed records of one or more extract_key rules.
type Index = sdkpack.Index

// JoinSpec describes one bounded hop inside a match rule's Joins chain.
type JoinSpec = sdkpack.JoinSpec

// RollupClass is one ordered classification clause inside a rollup rule.
type RollupClass = sdkpack.RollupClass

// RollupCollect gathers resolved string values across rollup items: sorted
// unique values by default, or the maximum integer under RollupCollectMaxInt.
type RollupCollect = sdkpack.RollupCollect

// Rule is one pipeline step.
type Rule = sdkpack.Rule

// ForEach iterates a list attribute of a fact.
type ForEach = sdkpack.ForEach

// Expr yields one string from a closed expression source and normalizer chain.
type Expr = sdkpack.Expr

// StableID hashes parts or named fields into a deterministic identifier.
type StableID = sdkpack.StableID

// Normalizer is one step of the closed normalizer set.
type Normalizer = sdkpack.Normalizer

// Predicate is a three-valued condition.
type Predicate = sdkpack.Predicate

// Output is one intent template a derive rule emits for admitted candidates.
type Output = sdkpack.Output

// Retraction names the key that lets a later run retract what this run wrote.
type Retraction = sdkpack.Retraction

// Limits are the pack's own bounds.
type Limits = sdkpack.Limits

// Sentinel errors forwarded from github.com/eshu-hq/eshu-sdk/rulepack.
var (
	ErrDecode  = sdkpack.ErrDecode
	ErrInvalid = sdkpack.ErrInvalid
)

// Decode strictly parses one pack document (YAML or JSON), applies defaults,
// and validates it.
func Decode(data []byte) (Pack, error) {
	return sdkpack.Decode(data)
}

// WeakerOf returns the weaker of two truth levels.
func WeakerOf(a, b TruthLevel) TruthLevel {
	return sdkpack.WeakerOf(a, b)
}
