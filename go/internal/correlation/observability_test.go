// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
)

func TestBuildSummaryCountsOutcomes(t *testing.T) {
	t.Parallel()

	evaluation := engine.Evaluation{
		OrderedRuleNames: []string{"extract-name", "match-image", "admit-workload"},
		Results: []engine.Result{
			{
				Candidate: model.Candidate{
					ID:               "winner",
					Kind:             "deployable_unit",
					CorrelationKey:   "sample-service",
					State:            model.CandidateStateAdmitted,
					Confidence:       0.92,
					RejectionReasons: nil,
				},
			},
			{
				Candidate: model.Candidate{
					ID:               "low-confidence",
					Kind:             "deployable_unit",
					CorrelationKey:   "sample-service-util",
					State:            model.CandidateStateRejected,
					Confidence:       0.41,
					RejectionReasons: []model.RejectionReason{model.RejectionReasonLowConfidence},
				},
			},
			{
				Candidate: model.Candidate{
					ID:               "tie-break-loser",
					Kind:             "deployable_unit",
					CorrelationKey:   "sample-service",
					State:            model.CandidateStateRejected,
					Confidence:       0.91,
					RejectionReasons: []model.RejectionReason{model.RejectionReasonLostTieBreak},
				},
			},
		},
	}

	summary := BuildSummary(evaluation)
	if summary.EvaluatedRules != 3 {
		t.Fatalf("EvaluatedRules = %d, want 3", summary.EvaluatedRules)
	}
	if summary.AdmittedCandidates != 1 {
		t.Fatalf("AdmittedCandidates = %d, want 1", summary.AdmittedCandidates)
	}
	if summary.RejectedCandidates != 2 {
		t.Fatalf("RejectedCandidates = %d, want 2", summary.RejectedCandidates)
	}
	if summary.ConflictCount != 1 {
		t.Fatalf("ConflictCount = %d, want 1", summary.ConflictCount)
	}
	if summary.LowConfidenceCount != 1 {
		t.Fatalf("LowConfidenceCount = %d, want 1", summary.LowConfidenceCount)
	}
}

func TestBuildSummaryCountsProvisionalStructuralAndExtendedStates(t *testing.T) {
	t.Parallel()

	result := func(id string, state model.CandidateState, reasons ...model.RejectionReason) engine.Result {
		return engine.Result{Candidate: model.Candidate{
			ID: id, Kind: "k", CorrelationKey: id, State: state, Confidence: 0.5, RejectionReasons: reasons,
		}}
	}
	summary := BuildSummary(engine.Evaluation{Results: []engine.Result{
		result("a", model.CandidateStateAdmitted),
		result("b", model.CandidateStateRejected, model.RejectionReasonStructuralMismatch),
		result("c", model.CandidateStateRejected, model.RejectionReasonStructuralMismatch, model.RejectionReasonLowConfidence),
		result("d", model.CandidateStateProvisional),
		result("e", model.CandidateStateAmbiguous),
		result("f", model.CandidateStateMissingEvidence),
		result("g", model.CandidateStateConflict),
		result("h", model.CandidateStateStale),
		result("i", model.CandidateStateSuperseded),
		result("j", model.CandidateStateSuperseded),
	}})

	want := Summary{
		AdmittedCandidates:        1,
		RejectedCandidates:        2,
		ProvisionalCandidates:     1,
		AmbiguousCandidates:       1,
		MissingEvidenceCandidates: 1,
		ConflictCandidates:        1,
		StaleCandidates:           1,
		SupersededCandidates:      2,
		StructuralMismatchCount:   2,
		LowConfidenceCount:        1,
	}
	if summary != want {
		t.Fatalf("BuildSummary() = %+v, want %+v", summary, want)
	}
	got := summary.AdmittedCandidates + summary.RejectedCandidates + summary.ProvisionalCandidates +
		summary.AmbiguousCandidates + summary.MissingEvidenceCandidates + summary.ConflictCandidates +
		summary.StaleCandidates + summary.SupersededCandidates
	if total := 10; got != total {
		t.Fatalf("state counters sum to %d, want %d (no candidate may be dropped)", got, total)
	}
}
