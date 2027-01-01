// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"errors"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// Errors returned by Evaluate. Each is wrapped with detail, so match with
// errors.Is.
var (
	// ErrInvalidFact means an input fact is malformed or duplicated.
	ErrInvalidFact = errors.New("invalid input fact")
	// ErrInputLimit means more input facts arrived than the pack allows.
	ErrInputLimit = errors.New("input fact limit exceeded")
	// ErrIntentLimit means the pack would emit more intents than it allows.
	// Evaluate returns no partial output in that case.
	ErrIntentLimit = errors.New("intent limit exceeded")
	// ErrIntentCollision means two decisions produced the same intent identity
	// with different content, which is a pack authoring defect.
	ErrIntentCollision = errors.New("intent identity collision")
)

// Fact is one normalized input record.
type Fact struct {
	ID         string
	Kind       string
	ScopeID    string
	Attributes map[string]any
	// Stale marks evidence from a superseded generation; any candidate that
	// leans on it is decided stale.
	Stale bool
	// TruthLevel is the evidence tier of this fact. Emitted truth never exceeds
	// the weakest tier among the facts a decision used. Empty means
	// pack.CoreTruthCeiling.
	TruthLevel pack.TruthLevel
	// SourceOrderKey is the envelope duplicate-winner key
	// (observed_at + fact id). Empty when the caller did not supply one.
	SourceOrderKey string
}

// Reason codes explain a non-admitted decision. They are stable identifiers
// operators can filter on.
const (
	ReasonNoMatch           = "no_match"
	ReasonKeyUnresolved     = "key_unresolved"
	ReasonForEachOverflow   = "for_each_overflow"
	ReasonIndexAmbiguous    = "index_ambiguous"
	ReasonMaxMatches        = "max_matches_exceeded"
	ReasonStaleEvidence     = "stale_evidence"
	ReasonPredicateFalse    = "predicate_false"
	ReasonPredicateUnknown  = "predicate_unknown"
	ReasonLowConfidence     = "low_confidence"
	ReasonBelowThreshold    = "provisional_confidence"
	ReasonGroupUnresolved   = "group_unresolved"
	ReasonTiedConfidence    = "tied_confidence"
	ReasonCompetingAdmitted = "competing_admitted"
	ReasonOutranked         = "outranked"
	ReasonOutputUnresolved  = "output_unresolved"
	ReasonAdmitted          = "admitted"
)

// Decision is the evaluated outcome for one candidate: one left record of a
// match rule judged by one admit rule.
type Decision struct {
	ID          string
	Rule        string
	State       model.CandidateState
	Reason      string
	Confidence  float64
	GroupKey    string
	Key         string
	LeftFactID  string
	RightFactID string
	// LeftScopeID and RightScopeID are the scopes the two facts were read
	// from; they differ when a cross_scope input joined across scopes.
	LeftScopeID   string
	RightScopeID  string
	TruthLevel    pack.TruthLevel
	TruthClamped  bool
	MatchedRules  []string
	RetractionKey string
	// CompetingWith lists the other candidates behind an ambiguous, conflict, or
	// superseded state, and the fact IDs behind an ambiguous index bucket.
	CompetingWith []string
	Explanation   map[string]string
}

// IntentKind names one emitted intent type.
type IntentKind string

// Intent kinds. admission_decision is emitted for every decision; the rest come
// from pack outputs and only for admitted decisions.
const (
	IntentNode              IntentKind = "node"
	IntentEdge              IntentKind = "edge"
	IntentNodeProperties    IntentKind = "node_properties"
	IntentFinding           IntentKind = "finding"
	IntentAdmissionDecision IntentKind = "admission_decision"
)

// Intent is one deterministic write request for core admission. Every intent
// carries the pack identity and the rules that produced it.
type Intent struct {
	Kind           IntentKind
	ID             string
	Label          string
	From           string
	To             string
	Properties     map[string]string
	ListProperties map[string][]string
	SourceOrderKey string
	LeftFactID     string
	DecisionID     string
	State          model.CandidateState
	PackName       string
	PackVersion    string
	PackDigest     string
	MatchedRules   []string
	TruthLevel     pack.TruthLevel
	RetractionKey  string
}

// Stats are operator-facing counters for one evaluation. The caller owns
// emitting them as metrics or log fields.
type Stats struct {
	Facts     int
	Records   int
	Decisions int
	Intents   int
	ByState   map[model.CandidateState]int
	ByReason  map[string]int
	Shadowed  int
	Clamped   int
}

// Result is the full deterministic output of one Evaluate call.
type Result struct {
	PackName    string
	PackVersion string
	PackDigest  string
	Decisions   []Decision
	Intents     []Intent
	Stats       Stats
}
