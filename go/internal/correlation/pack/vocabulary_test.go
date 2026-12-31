// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract"
)

// TestTruthLevelsMatchTheQuerySurface keeps the pack truth scale identical to
// the one the API serves, so a clamped level means the same thing end to end.
func TestTruthLevelsMatchTheQuerySurface(t *testing.T) {
	t.Parallel()

	for pairName, pair := range map[string][2]string{
		"exact":    {string(pack.TruthLevelExact), string(apicontract.TruthLevelExact)},
		"derived":  {string(pack.TruthLevelDerived), string(apicontract.TruthLevelDerived)},
		"partial":  {string(pack.TruthLevelPartial), string(apicontract.TruthLevelPartial)},
		"fallback": {string(pack.TruthLevelFallback), string(apicontract.TruthLevelFallback)},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: pack %q != apicontract %q", pairName, pair[0], pair[1])
		}
	}
	order := []pack.TruthLevel{pack.TruthLevelExact, pack.TruthLevelDerived, pack.TruthLevelPartial, pack.TruthLevelFallback}
	for i := 1; i < len(order); i++ {
		if order[i-1].Rank() <= order[i].Rank() {
			t.Errorf("rank(%s) must exceed rank(%s)", order[i-1], order[i])
		}
	}
	if pack.CoreTruthCeiling.Rank() >= pack.TruthLevelExact.Rank() {
		t.Error("core ceiling must sit below exact: packs never claim authoritative truth")
	}
}

// TestCandidateStatesAlignWithAdmissionDecisions pins the 8-state vocabulary to
// the shared reducer admission decision states for every state they share, and
// documents the three pack-only states.
func TestCandidateStatesAlignWithAdmissionDecisions(t *testing.T) {
	t.Parallel()

	shared := map[model.CandidateState]decision.AdmissionState{
		model.CandidateStateAdmitted:        decision.AdmissionStateAdmitted,
		model.CandidateStateRejected:        decision.AdmissionStateRejected,
		model.CandidateStateAmbiguous:       decision.AdmissionStateAmbiguous,
		model.CandidateStateStale:           decision.AdmissionStateStale,
		model.CandidateStateMissingEvidence: decision.AdmissionStateMissingEvidence,
	}
	for candidate, admission := range shared {
		if string(candidate) != string(admission) {
			t.Errorf("candidate state %q != admission decision state %q", candidate, admission)
		}
	}
	all := []model.CandidateState{
		model.CandidateStateAdmitted, model.CandidateStateRejected, model.CandidateStateProvisional,
		model.CandidateStateAmbiguous, model.CandidateStateMissingEvidence, model.CandidateStateConflict,
		model.CandidateStateStale, model.CandidateStateSuperseded,
	}
	if len(all) != 8 {
		t.Fatalf("expected the 8-state vocabulary, have %d", len(all))
	}
	for _, s := range all {
		if err := s.Validate(); err != nil {
			t.Errorf("state %q: %v", s, err)
		}
	}
}
