// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestZeroRefreshEligible pins every gate of the #12436 zero-refresh scope
// check: a prior generation must exist, the collector must be in the lane's
// allowlist, and the generation must be complete by both the claim flag and
// the repository fact's delta_generation marker (the projector claim scan
// does not stamp IsDelta for non-union deltas).
func TestZeroRefreshEligible(t *testing.T) {
	t.Parallel()

	eligibleScope := scope.IngestionScope{
		ScopeID:                  "repo:demo",
		CollectorKind:            scope.CollectorGit,
		PreviousGenerationExists: true,
	}
	full := scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo"}
	deltaRepoFact := facts.Envelope{
		FactID: "repo-1", FactKind: "repository",
		Payload: map[string]any{"delta_generation": true, "path": "/r"},
	}
	fullRepoFact := facts.Envelope{
		FactID: "repo-1", FactKind: "repository",
		Payload: map[string]any{"path": "/r"},
	}
	legacyDeltaRepoFact := deltaRepoFact
	legacyDeltaRepoFact.FactKind = "repositoryFact"

	cases := []struct {
		name       string
		scope      scope.IngestionScope
		generation scope.ScopeGeneration
		facts      []facts.Envelope
		want       bool
	}{
		{name: "eligible empty", scope: eligibleScope, generation: full, want: true},
		{name: "eligible with full repository fact", scope: eligibleScope, generation: full, facts: []facts.Envelope{fullRepoFact}, want: true},
		{name: "first generation", scope: func() scope.IngestionScope { s := eligibleScope; s.PreviousGenerationExists = false; return s }(), generation: full, want: false},
		{name: "ineligible collector", scope: func() scope.IngestionScope { s := eligibleScope; s.CollectorKind = scope.CollectorAWS; return s }(), generation: full, want: false},
		{name: "generation flagged delta", scope: eligibleScope, generation: scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo", IsDelta: true}, want: false},
		{name: "repository delta_generation fact", scope: eligibleScope, generation: full, facts: []facts.Envelope{deltaRepoFact}, want: false},
		{name: "legacy repositoryFact delta_generation", scope: eligibleScope, generation: full, facts: []facts.Envelope{legacyDeltaRepoFact}, want: false},
		{name: "mixed-case padded collector kind", scope: func() scope.IngestionScope { s := eligibleScope; s.CollectorKind = "  GiT "; return s }(), generation: full, want: true},
		{name: "blank collector kind", scope: func() scope.IngestionScope { s := eligibleScope; s.CollectorKind = "  "; return s }(), generation: full, want: false},
		{name: "union base generation set", scope: eligibleScope, generation: scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo", DeltaUnionBaseGenerationID: " gen-1 "}, want: false},
		{name: "union base commit set", scope: eligibleScope, generation: scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo", DeltaUnionBaseCommitSHA: "abc123"}, want: false},
		{name: "delta baseline commit set", scope: eligibleScope, generation: scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo", DeltaBaselineCommitSHA: "abc123"}, want: false},
		{name: "whitespace-only base markers", scope: eligibleScope, generation: scope.ScopeGeneration{GenerationID: "gen-2", ScopeID: "repo:demo", DeltaUnionBaseGenerationID: "  ", DeltaUnionBaseCommitSHA: " ", DeltaBaselineCommitSHA: "\t"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ZeroRefreshEligible(tc.scope, tc.generation, NewFactLookup(tc.facts), scope.CollectorGit, scope.CollectorGrafana)
			if got != tc.want {
				t.Fatalf("ZeroRefreshEligible() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestZeroRefreshEligibleNormalizesAllowlist proves a mis-cased or padded
// allowlist entry still matches the canonical scope kind.
func TestZeroRefreshEligibleNormalizesAllowlist(t *testing.T) {
	t.Parallel()
	s := scope.IngestionScope{ScopeID: "s", CollectorKind: scope.CollectorGrafana, PreviousGenerationExists: true}
	if !ZeroRefreshEligible(s, scope.ScopeGeneration{GenerationID: "g"}, NewFactLookup(nil), " Grafana ") {
		t.Fatal("ZeroRefreshEligible() with padded mixed-case allowlist = false, want true")
	}
}

// TestZeroRefreshEligibleRequiresAllowlist proves an empty allowlist never
// admits a scope, so a lane cannot accidentally fan out for every collector.
func TestZeroRefreshEligibleRequiresAllowlist(t *testing.T) {
	t.Parallel()
	s := scope.IngestionScope{ScopeID: "s", CollectorKind: scope.CollectorGit, PreviousGenerationExists: true}
	if ZeroRefreshEligible(s, scope.ScopeGeneration{GenerationID: "g"}, NewFactLookup(nil)) {
		t.Fatal("ZeroRefreshEligible() with no collectors = true, want false")
	}
}
