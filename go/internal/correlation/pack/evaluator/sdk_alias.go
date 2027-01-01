// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	sdkeval "github.com/eshu-hq/eshu-sdk/rulepack/evaluator"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// Sentinel errors forwarded from github.com/eshu-hq/eshu-sdk/rulepack/evaluator.
var (
	ErrInvalidFact     = sdkeval.ErrInvalidFact
	ErrInputLimit      = sdkeval.ErrInputLimit
	ErrIntentLimit     = sdkeval.ErrIntentLimit
	ErrIntentCollision = sdkeval.ErrIntentCollision
)

// Reason codes forwarded from github.com/eshu-hq/eshu-sdk/rulepack/evaluator.
const (
	ReasonNoMatch           = sdkeval.ReasonNoMatch
	ReasonKeyUnresolved     = sdkeval.ReasonKeyUnresolved
	ReasonForEachOverflow   = sdkeval.ReasonForEachOverflow
	ReasonIndexAmbiguous    = sdkeval.ReasonIndexAmbiguous
	ReasonMaxMatches        = sdkeval.ReasonMaxMatches
	ReasonStaleEvidence     = sdkeval.ReasonStaleEvidence
	ReasonPredicateFalse    = sdkeval.ReasonPredicateFalse
	ReasonPredicateUnknown  = sdkeval.ReasonPredicateUnknown
	ReasonLowConfidence     = sdkeval.ReasonLowConfidence
	ReasonBelowThreshold    = sdkeval.ReasonBelowThreshold
	ReasonGroupUnresolved   = sdkeval.ReasonGroupUnresolved
	ReasonTiedConfidence    = sdkeval.ReasonTiedConfidence
	ReasonCompetingAdmitted = sdkeval.ReasonCompetingAdmitted
	ReasonOutranked         = sdkeval.ReasonOutranked
	ReasonOutputUnresolved  = sdkeval.ReasonOutputUnresolved
	ReasonAdmitted          = sdkeval.ReasonAdmitted
)

// IntentKind constants forwarded from github.com/eshu-hq/eshu-sdk/rulepack/evaluator.
const (
	IntentNode              = sdkeval.IntentNode
	IntentEdge              = sdkeval.IntentEdge
	IntentNodeProperties    = sdkeval.IntentNodeProperties
	IntentFinding           = sdkeval.IntentFinding
	IntentAdmissionDecision = sdkeval.IntentAdmissionDecision
)

// Types aliased from github.com/eshu-hq/eshu-sdk/rulepack/evaluator.
type (
	Fact       = sdkeval.Fact
	Decision   = sdkeval.Decision
	IntentKind = sdkeval.IntentKind
	Intent     = sdkeval.Intent
	Stats      = sdkeval.Stats
	Result     = sdkeval.Result
)

// Evaluate executes a validated rule pack over facts and returns deterministic
// admission decisions and intents.
func Evaluate(p pack.Pack, facts []Fact) (Result, error) {
	return sdkeval.Evaluate(p, facts)
}

// EvaluateForScope executes a validated rule pack for targetScopeID.
func EvaluateForScope(p pack.Pack, targetScopeID string, facts []Fact) (Result, error) {
	return sdkeval.EvaluateForScope(p, targetScopeID, facts)
}
