// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"reflect"
	"testing"
)

// TestAggregateCandidateSortsEvidenceKinds pins the Wave 2 migration of
// aggregateCandidate from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): the evidence_kinds detail must list the
// distinct evidence kinds in ascending order regardless of fact order.
func TestAggregateCandidateSortsEvidenceKinds(t *testing.T) {
	t.Parallel()

	key := entityTriple{SourceEntityID: "s", TargetEntityID: "t", RelationshipType: "depends_on"}
	facts := []EvidenceFact{
		{EvidenceKind: "zeta", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.5},
		{EvidenceKind: "alpha", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.9},
		{EvidenceKind: "mid", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.1},
		{EvidenceKind: "alpha", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.4},
	}

	candidate := aggregateCandidate(key, facts)

	kinds, ok := candidate.Details["evidence_kinds"].([]string)
	if !ok {
		t.Fatalf("evidence_kinds = %#v, want []string", candidate.Details["evidence_kinds"])
	}
	if want := []string{"alpha", "mid", "zeta"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("evidence_kinds = %q, want %q", kinds, want)
	}
	if candidate.EvidenceCount != len(facts) {
		t.Fatalf("EvidenceCount = %d, want %d", candidate.EvidenceCount, len(facts))
	}
}
