// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package model

import sdkmodel "github.com/eshu-hq/eshu-sdk/rulepack/model"

// CandidateState describes the admission lifecycle of one correlation result.
type CandidateState = sdkmodel.CandidateState

const (
	// CandidateStateRejected means the evidence group was evaluated and rejected.
	CandidateStateRejected = sdkmodel.CandidateStateRejected
	// CandidateStateProvisional means the evidence group is valid but not yet admitted.
	CandidateStateProvisional = sdkmodel.CandidateStateProvisional
	// CandidateStateAdmitted means the evidence group met admission requirements.
	CandidateStateAdmitted = sdkmodel.CandidateStateAdmitted
	// CandidateStateAmbiguous means equally credible candidates competed for the
	// same subject and the evaluator abstained instead of picking one.
	CandidateStateAmbiguous = sdkmodel.CandidateStateAmbiguous
	// CandidateStateMissingEvidence means required evidence was absent or could
	// not be parsed, so the evaluator failed closed.
	CandidateStateMissingEvidence = sdkmodel.CandidateStateMissingEvidence
	// CandidateStateConflict means contradictory or over-bound evidence blocked
	// a decision.
	CandidateStateConflict = sdkmodel.CandidateStateConflict
	// CandidateStateStale means the supporting evidence was marked stale.
	CandidateStateStale = sdkmodel.CandidateStateStale
	// CandidateStateSuperseded means a strictly more credible candidate won the
	// same subject.
	CandidateStateSuperseded = sdkmodel.CandidateStateSuperseded
)

// RejectionReason records why a candidate stayed queryable but was not admitted.
type RejectionReason = sdkmodel.RejectionReason

const (
	// RejectionReasonLowConfidence marks candidates that missed the confidence gate.
	RejectionReasonLowConfidence = sdkmodel.RejectionReasonLowConfidence
	// RejectionReasonStructuralMismatch marks candidates that missed structural evidence requirements.
	RejectionReasonStructuralMismatch = sdkmodel.RejectionReasonStructuralMismatch
	// RejectionReasonLostTieBreak marks candidates that lost deterministic winner selection.
	RejectionReasonLostTieBreak = sdkmodel.RejectionReasonLostTieBreak
)

// EvidenceAtom is one normalized evidence record attached to a candidate.
type EvidenceAtom = sdkmodel.EvidenceAtom

// Candidate describes one correlation candidate before canonical materialization.
type Candidate = sdkmodel.Candidate

// ConfidenceInRange reports whether value is a finite number within [0,1].
func ConfidenceInRange(value float64) bool {
	return sdkmodel.ConfidenceInRange(value)
}
