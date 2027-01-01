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

// Enum types aliased from github.com/eshu-hq/eshu-sdk/rulepack.
type (
	RuleKind        = sdkpack.RuleKind
	ScopeMode       = sdkpack.ScopeMode
	ConflictPolicy  = sdkpack.ConflictPolicy
	DuplicatePolicy = sdkpack.DuplicatePolicy
	TiePolicy       = sdkpack.TiePolicy
	TruthLevel      = sdkpack.TruthLevel
	OutputKind      = sdkpack.OutputKind
	NormalizerOp    = sdkpack.NormalizerOp
	PredicateOp     = sdkpack.PredicateOp
	AggregateMode   = sdkpack.AggregateMode
)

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

// Document types aliased from github.com/eshu-hq/eshu-sdk/rulepack.
type (
	Pack          = sdkpack.Pack
	Metadata      = sdkpack.Metadata
	Input         = sdkpack.Input
	Index         = sdkpack.Index
	JoinSpec      = sdkpack.JoinSpec
	RollupClass   = sdkpack.RollupClass
	RollupCollect = sdkpack.RollupCollect
	Rule          = sdkpack.Rule
	ForEach       = sdkpack.ForEach
	Expr          = sdkpack.Expr
	StableID      = sdkpack.StableID
	Normalizer    = sdkpack.Normalizer
	Predicate     = sdkpack.Predicate
	Output        = sdkpack.Output
	Retraction    = sdkpack.Retraction
	Limits        = sdkpack.Limits
)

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

// CheckAnchoredRE2 verifies pattern is a valid RE2 expression anchored at both
// ends of the whole input and that group names a capture group it contains.
func CheckAnchoredRE2(pattern string, group int) error {
	return sdkpack.CheckAnchoredRE2(pattern, group)
}

// WeakerOf returns the weaker of two truth levels.
func WeakerOf(a, b TruthLevel) TruthLevel {
	return sdkpack.WeakerOf(a, b)
}
