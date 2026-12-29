// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestFenceAfterGenerationAware pins the #12769 rule: within one generation
// the lease token decides, across generations observed_at decides, then the
// token, then the bytewise greater generation_id.
func TestFenceAfterGenerationAware(t *testing.T) {
	t1 := t0.Add(time.Hour)
	for _, tc := range []struct {
		name  string
		f, o  Fence
		after bool
	}{
		{"newer generation first lease beats older retried generation", Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t1}, Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, true},
		{"older generation retry is not after newer generation", Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t1}, false},
		{"cross generation same instant higher token", Fence{GenerationID: "gen-b", Token: 2, ObservedAt: t0}, Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0}, true},
		{"cross generation same instant lower token", Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t0}, Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, false},
		{"cross generation identical token and instant greater generation", Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t0}, Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0}, true},
		{"cross generation identical token and instant lesser generation", Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0}, Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t0}, false},
		{"same generation retry beats stale lease with later clock", Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0.Add(5 * time.Second)}, true},
		{"same generation stale lease with later clock is not after", Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0.Add(5 * time.Second)}, Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, false},
		{"same generation same token later instant", Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t1}, Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, true},
		{"same generation replay", Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, Fence{GenerationID: "gen-a", Token: 2, ObservedAt: t0}, false},
	} {
		if got := tc.f.After(tc.o); got != tc.after {
			t.Errorf("%s: After = %v, want %v", tc.name, got, tc.after)
		}
	}
}

func TestFenceEqualRequiresSameGeneration(t *testing.T) {
	if (Fence{GenerationID: "gen-a", Token: 1, ObservedAt: t0}).Equal(Fence{GenerationID: "gen-b", Token: 1, ObservedAt: t0}) {
		t.Fatal("fences of two generations must not be Equal")
	}
}

// TestBuildersStampEnvelopeGenerationOnFence proves every builder carries
// the fact's generation on node and deletion fences, so the writer compares
// generations rather than a lease token alone.
func TestBuildersStampEnvelopeGenerationOnFence(t *testing.T) {
	if got := FenceOf(facts.Envelope{GenerationID: "gen-x", FencingToken: 3, ObservedAt: t0}); got != (Fence{GenerationID: "gen-x", Token: 3, ObservedAt: t0}) {
		t.Fatalf("FenceOf = %#v", got)
	}
	alerts, _ := BuildSecurityAlertGraph(SecurityAlertInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes: []facts.Envelope{dependencyAlertFact("7", 1, "CVE-2026-0001")},
	})
	cicd, _ := BuildCICDGraph(CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{ciRun("100", "repo-api", 1)}})
	tomb := sbomDoc("doc-0", 1)
	tomb.IsTombstone = true
	sbom, _ := BuildSBOMAttestationGraph(SBOMInput{
		ScopeID: testScope, GenerationID: testGen,
		Envelopes:   []facts.Envelope{sbomDoc("doc-1", 1), tomb},
		Attachments: []SBOMAttachment{attached("doc-1", digestA)},
	})
	for name, write := range map[string]Write{"alerts": alerts, "cicd": cicd, "sbom": sbom} {
		if len(write.Nodes) == 0 {
			t.Fatalf("%s built no nodes", name)
		}
		for _, n := range write.Nodes {
			if n.Fence.GenerationID != testGen {
				t.Errorf("%s node %s fence generation = %q, want %q", name, n.ID, n.Fence.GenerationID, testGen)
			}
		}
		for _, d := range write.Deletions {
			if d.Fence.GenerationID != testGen {
				t.Errorf("%s deletion %s fence generation = %q, want %q", name, d.ID, d.Fence.GenerationID, testGen)
			}
		}
	}
	if len(sbom.Deletions) != 1 {
		t.Fatalf("sbom deletions = %#v, want the tombstoned doc-0", sbom.Deletions)
	}
}
