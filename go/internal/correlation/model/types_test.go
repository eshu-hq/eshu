// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package model

import (
	"math"
	"testing"
)

func TestCandidateStateValidate(t *testing.T) {
	t.Parallel()

	for _, state := range []CandidateState{
		CandidateStateRejected,
		CandidateStateProvisional,
		CandidateStateAdmitted,
	} {
		if err := state.Validate(); err != nil {
			t.Fatalf("Validate(%q) error = %v, want nil", state, err)
		}
	}
}

func TestCandidateStateValidateRejectsUnknownValue(t *testing.T) {
	t.Parallel()

	if err := CandidateState("mystery").Validate(); err == nil {
		t.Fatal("Validate(mystery) error = nil, want non-nil")
	}
}

func TestCandidateValidateRequiresConfidenceWithinUnitInterval(t *testing.T) {
	t.Parallel()

	candidate := Candidate{
		ID:             "candidate-1",
		Kind:           "deployable_unit",
		CorrelationKey: "sample-service",
		State:          CandidateStateProvisional,
		Confidence:     1.2,
	}

	if err := candidate.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want non-nil")
	}
}

func TestCandidateValidateRequiresCorrelationKey(t *testing.T) {
	t.Parallel()

	candidate := Candidate{
		ID:         "candidate-1",
		Kind:       "deployable_unit",
		State:      CandidateStateProvisional,
		Confidence: 0.8,
	}

	if err := candidate.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want non-nil")
	}
}

func TestCandidateStateValidateAcceptsExtendedAdmissionStates(t *testing.T) {
	t.Parallel()

	for _, state := range []CandidateState{
		CandidateStateAmbiguous,
		CandidateStateMissingEvidence,
		CandidateStateConflict,
		CandidateStateStale,
		CandidateStateSuperseded,
	} {
		if err := state.Validate(); err != nil {
			t.Fatalf("Validate(%q) error = %v, want nil", state, err)
		}
	}
}

func TestCandidateAndEvidenceValidateRejectNonFiniteConfidence(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		value   float64
		wantErr bool
	}{
		"nan":      {math.NaN(), true},
		"pos-inf":  {math.Inf(1), true},
		"neg-inf":  {math.Inf(-1), true},
		"above-1":  {1.0000001, true},
		"below-0":  {-0.0000001, true},
		"in-range": {0.5, false},
	} {
		candidate := Candidate{ID: "c", Kind: "k", CorrelationKey: "key", State: CandidateStateAdmitted, Confidence: tc.value}
		atom := EvidenceAtom{ID: "e", SourceSystem: "s", EvidenceType: "t", ScopeID: "scope", Key: "k", Confidence: tc.value}
		if got := candidate.Validate() != nil; got != tc.wantErr {
			t.Errorf("%s: Candidate.Validate error present = %v, want %v", name, got, tc.wantErr)
		}
		if got := atom.Validate() != nil; got != tc.wantErr {
			t.Errorf("%s: EvidenceAtom.Validate error present = %v, want %v", name, got, tc.wantErr)
		}
	}
}

func TestConfidenceInRange(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		value float64
		want  bool
	}{
		"zero":    {0, true},
		"mid":     {0.5, true},
		"one":     {1, true},
		"below-0": {-0.01, false},
		"above-1": {1.01, false},
		"nan":     {math.NaN(), false},
		"pos-inf": {math.Inf(1), false},
		"neg-inf": {math.Inf(-1), false},
	} {
		if got := ConfidenceInRange(tc.value); got != tc.want {
			t.Errorf("%s: ConfidenceInRange(%v) = %v, want %v", name, tc.value, got, tc.want)
		}
	}
}
