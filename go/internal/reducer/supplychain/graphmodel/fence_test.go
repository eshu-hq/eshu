// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// sameInstantOtherZone is t0 in a zero-offset zone that is not time.UTC:
// the same instant, but a different time.Location, so struct == on a Fence
// reports a difference the fence rule must not see.
var sameInstantOtherZone = t0.In(time.FixedZone("UTC+0", 0))

func TestBuildCICDGraphSameInstantOtherZoneConflictDropsEdge(t *testing.T) {
	other := ciRun("100", "repo-other", 1)
	other.ObservedAt = sameInstantOtherZone
	write, stats := BuildCICDGraph(CICDInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{ciRun("100", "repo-api", 1), other},
	})
	if len(write.Nodes) != 1 || len(write.Nodes[0].Edges) != 0 || stats.AmbiguousSkipped != 1 {
		t.Fatalf("equal-instant facts that disagree on the repository must drop RUNS_PIPELINE: nodes %#v stats %#v", write.Nodes, stats)
	}
}

func TestBuildSBOMGraphSameInstantOtherZoneTombstoneWins(t *testing.T) {
	tomb := sbomDoc("doc-1", 1)
	tomb.IsTombstone = true
	tomb.ObservedAt = sameInstantOtherZone
	write, _ := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), tomb},
		Attachments: []SBOMAttachment{attached("doc-1", digestA)},
	})
	if len(write.Nodes) != 0 || len(write.Deletions) != 1 || write.Deletions[0].ID != "doc-1" {
		t.Fatalf("a tombstone at an equal fence must win: %#v", write)
	}
}

func TestBuildSecurityAlertGraphSameInstantOtherZoneAdvisoryConflict(t *testing.T) {
	other := dependencyAlertFact("7", 1, "CVE-2026-0009")
	other.ObservedAt = sameInstantOtherZone
	write, stats := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1, "CVE-2026-0001"), other},
	})
	want := []Edge{{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"}}
	if len(write.Nodes) != 1 || !reflect.DeepEqual(write.Nodes[0].Edges, want) || stats.AmbiguousSkipped != 1 {
		t.Fatalf("edges = %#v stats = %#v", write.Nodes, stats)
	}
}

func TestFenceEqual(t *testing.T) {
	base := Fence{Token: 4, ObservedAt: t0}
	for _, tc := range []struct {
		name  string
		other Fence
		want  bool
	}{
		{"same", Fence{Token: 4, ObservedAt: t0}, true},
		{"same instant other zone", Fence{Token: 4, ObservedAt: sameInstantOtherZone}, true},
		{"same instant monotonic stripped", Fence{Token: 4, ObservedAt: t0.Round(0)}, true},
		{"other token", Fence{Token: 5, ObservedAt: t0}, false},
		{"other instant", Fence{Token: 4, ObservedAt: t0.Add(time.Nanosecond)}, false},
	} {
		if got := base.Equal(tc.other); got != tc.want {
			t.Fatalf("%s: Equal = %v, want %v", tc.name, got, tc.want)
		}
	}
}
