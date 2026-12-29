// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repodepfixture

import "testing"

func TestConcurrencyFactsAndEvidence(t *testing.T) {
	t.Parallel()

	envelopes := ConcurrencyFacts()
	catalog := RepositoryCatalog(envelopes)
	if got, want := len(catalog), 11; got != want {
		t.Fatalf("len(RepositoryCatalog) = %d, want %d", got, want)
	}
	evidence := DiscoveredEvidence(envelopes)
	if got, want := len(evidence), 8; got != want {
		t.Fatalf("len(DiscoveredEvidence) = %d, want %d", got, want)
	}
}

func TestBackfillProofFactsPreservesDualArmAndCardinalities(t *testing.T) {
	t.Parallel()

	envelopes := BackfillProofFacts()
	dualArm := 0
	for _, env := range envelopes {
		if _, ok := env.Payload["linked_repo_id"]; ok {
			dualArm++
		}
	}
	if dualArm != 1 {
		t.Fatalf("dual-arm facts = %d, want 1", dualArm)
	}
	if got, want := len(DiscoveredEvidence(envelopes)), 8; got != want {
		t.Fatalf("len(DiscoveredEvidence(BackfillProofFacts)) = %d, want %d", got, want)
	}
}
