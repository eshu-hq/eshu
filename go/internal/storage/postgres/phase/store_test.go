// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package phase

import (
	"testing"

	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

// TestHasReadinessGatePhaseRowDistinguishesGateConditions pins the
// readiness-gate predicate: only canonical-nodes-committed rows whose source
// run equals the generation, in a readiness keyspace, open the gate. It
// kills the hasReadinessGatePhaseRow cond mutant (!= to ==, which rejects
// the one row this table accepts and accepts the wrong-phase row) and the
// logic mutant (|| to &&, which accepts every partial-match row).
func TestHasReadinessGatePhaseRowDistinguishesGateConditions(t *testing.T) {
	t.Parallel()

	matchingKey := gpphase.PhaseKey{
		ScopeID:          "scope-a",
		AcceptanceUnitID: "repo-a",
		SourceRunID:      "gen-1",
		GenerationID:     "gen-1",
		Keyspace:         gpphase.KeyspaceCloudResourceUID,
	}
	for _, tc := range []struct {
		name string
		row  gpphase.PhaseState
		want bool
	}{
		{
			name: "canonical phase with matching run and readiness keyspace opens the gate",
			row:  gpphase.PhaseState{Key: matchingKey, Phase: gpphase.PhaseCanonicalNodesCommitted},
			want: true,
		},
		{
			name: "whitespace around the run still matches after normalization",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: " gen-1 ", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceSecurityGroupRuleUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
			want: true,
		},
		{
			name: "wrong phase never opens the gate even with matching run",
			row: gpphase.PhaseState{
				Key:   matchingKey,
				Phase: gpphase.PhaseSemanticNodesCommitted,
			},
		},
		{
			name: "run mismatch never opens the gate even with canonical phase",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: "run-9", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceCloudResourceUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
		},
		{
			name: "non-readiness keyspace never opens the gate",
			row: gpphase.PhaseState{
				Key:   gpphase.PhaseKey{ScopeID: "scope-a", AcceptanceUnitID: "repo-a", SourceRunID: "gen-1", GenerationID: "gen-1", Keyspace: gpphase.KeyspaceCodeEntitiesUID},
				Phase: gpphase.PhaseCanonicalNodesCommitted,
			},
		},
	} {
		if got := hasReadinessGatePhaseRow([]gpphase.PhaseState{tc.row}); got != tc.want {
			t.Errorf("%s: hasReadinessGatePhaseRow = %v, want %v", tc.name, got, tc.want)
		}
	}
	if hasReadinessGatePhaseRow(nil) {
		t.Error("hasReadinessGatePhaseRow(nil) = true, want false")
	}
}
