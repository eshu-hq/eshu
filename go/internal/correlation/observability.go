// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
)

// Summary captures lightweight counters for correlation execution reporting.
//
// Every admission state has its own counter, so TotalCandidates equals the
// number of evaluated results and no state is silently dropped. The two
// rejection-reason counters (ConflictCount, LowConfidenceCount,
// StructuralMismatchCount) count reasons, not candidates: one rejected candidate
// can contribute to several.
type Summary struct {
	EvaluatedRules            int
	AdmittedCandidates        int
	RejectedCandidates        int
	ProvisionalCandidates     int
	AmbiguousCandidates       int
	MissingEvidenceCandidates int
	ConflictCandidates        int
	StaleCandidates           int
	SupersededCandidates      int
	ConflictCount             int
	LowConfidenceCount        int
	StructuralMismatchCount   int
}

// TotalCandidates returns the number of candidates counted across every
// admission state.
func (s Summary) TotalCandidates() int {
	return s.AdmittedCandidates + s.RejectedCandidates + s.ProvisionalCandidates +
		s.AmbiguousCandidates + s.MissingEvidenceCandidates + s.ConflictCandidates +
		s.StaleCandidates + s.SupersededCandidates
}

// BuildSummary reduces one evaluation into operator-facing counters.
func BuildSummary(evaluation engine.Evaluation) Summary {
	summary := Summary{
		EvaluatedRules: len(evaluation.OrderedRuleNames),
	}
	for _, result := range evaluation.Results {
		switch result.Candidate.State {
		case model.CandidateStateAdmitted:
			summary.AdmittedCandidates++
		case model.CandidateStateRejected:
			summary.RejectedCandidates++
		case model.CandidateStateProvisional:
			summary.ProvisionalCandidates++
		case model.CandidateStateAmbiguous:
			summary.AmbiguousCandidates++
		case model.CandidateStateMissingEvidence:
			summary.MissingEvidenceCandidates++
		case model.CandidateStateConflict:
			summary.ConflictCandidates++
		case model.CandidateStateStale:
			summary.StaleCandidates++
		case model.CandidateStateSuperseded:
			summary.SupersededCandidates++
		}
		for _, reason := range result.Candidate.RejectionReasons {
			switch reason {
			case model.RejectionReasonLowConfidence:
				summary.LowConfidenceCount++
			case model.RejectionReasonLostTieBreak:
				summary.ConflictCount++
			case model.RejectionReasonStructuralMismatch:
				summary.StructuralMismatchCount++
			}
		}
	}
	return summary
}
