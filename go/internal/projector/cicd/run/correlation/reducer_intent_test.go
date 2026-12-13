// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildReducerIntentNoFactNoIntent(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{FactKind: "file"}})
	if _, ok := BuildReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a ci_cd_run_correlation intent without any trigger fact")
	}
}

func TestBuildReducerIntentEmptyGeneration(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup(nil)
	if _, ok := BuildReducerIntent("scope-1", "gen-1", lookup); ok {
		t.Fatal("queued a ci_cd_run_correlation intent for a generation with no facts at all")
	}
}

func TestBuildReducerIntentFromRunFact(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: "file"},
		{
			FactKind:      facts.CICDRunFactKind,
			FactID:        "run-fact-1",
			CollectorKind: "github_actions",
			SourceRef:     facts.Ref{SourceSystem: "github_actions"},
		},
	})
	intent, ok := BuildReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a ci.run fact")
	}
	if intent.Domain != reducer.DomainCICDRunCorrelation {
		t.Fatalf("intent.Domain = %q, want ci_cd_run_correlation", intent.Domain)
	}
	if intent.EntityKey != "ci_cd_run_correlation:scope-1" {
		t.Fatalf("intent.EntityKey = %q", intent.EntityKey)
	}
	if intent.Reason != "ci/cd run-scoped evidence observed" {
		t.Fatalf("intent.Reason = %q", intent.Reason)
	}
	if intent.FactID != "run-fact-1" {
		t.Fatalf("intent.FactID = %q, want the ci.run fact", intent.FactID)
	}
	if intent.SourceSystem != "github_actions" {
		t.Fatalf("intent.SourceSystem = %q, want %q", intent.SourceSystem, "github_actions")
	}
}

// TestBuildReducerIntentFromArtifactOnly proves an
// artifact-only generation (no co-located ci.run) still triggers the
// correlation intent so the reducer can run its bounded historical-run patch
// (#5770).
func TestBuildReducerIntentFromArtifactOnly(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: facts.CICDArtifactFactKind, FactID: "artifact-fact-1", CollectorKind: "github_actions"},
	})
	intent, ok := BuildReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for an artifact-only generation")
	}
	if intent.FactID != "artifact-fact-1" {
		t.Fatalf("intent.FactID = %q, want the ci.artifact fact", intent.FactID)
	}
}

// TestBuildReducerIntentPrefersRunOverArtifact pins the
// documented anchor rule: when both ci.run and ci.artifact are present in the
// same generation, the run is the anchor even when the artifact appears
// earlier in the generation's original input order.
func TestBuildReducerIntentPrefersRunOverArtifact(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactKind: facts.CICDArtifactFactKind, FactID: "artifact-fact-2", CollectorKind: "github_actions"},
		{FactKind: facts.CICDRunFactKind, FactID: "run-fact-2", CollectorKind: "github_actions"},
	})
	intent, ok := BuildReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued when both a run and an artifact are present")
	}
	if intent.FactID != "run-fact-2" {
		t.Fatalf("intent.FactID = %q, want the run fact run-fact-2 (the anchor), even though the artifact fact appears first in input order", intent.FactID)
	}
}

// TestBuildReducerIntentSourceSystemFallsBackToCollectorKind
// pins the two-tier projectorintent.SourceSystem label this family uses
// verbatim: SourceRef.SourceSystem wins when set, else the trimmed
// CollectorKind.
func TestBuildReducerIntentSourceSystemFallsBackToCollectorKind(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      facts.CICDRunFactKind,
		FactID:        "run-fact-3",
		CollectorKind: "  github_actions  ",
	}})
	intent, ok := BuildReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a ci.run fact")
	}
	if intent.SourceSystem != "github_actions" {
		t.Fatalf("intent.SourceSystem = %q, want the trimmed CollectorKind fallback", intent.SourceSystem)
	}
}

// TestBuildReducerIntentSourceSystemPrefersSourceRef pins the
// tier ORDER, which the fallback test above cannot: it sets SourceRef.SourceSystem
// and CollectorKind to different values, so a regression that swapped the two
// tiers would change the result. A test where both tiers carry the same value
// passes either way and proves only that a label was produced.
func TestBuildReducerIntentSourceSystemPrefersSourceRef(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactKind:      facts.CICDRunFactKind,
		FactID:        "run-fact-4",
		CollectorKind: "gitlab_ci",
		SourceRef:     facts.Ref{SourceSystem: "  github_actions  "},
	}})
	intent, ok := BuildReducerIntent("scope-1", "gen-1", lookup)
	if !ok {
		t.Fatal("no intent queued for a ci.run fact")
	}
	if intent.SourceSystem != "github_actions" {
		t.Fatalf("intent.SourceSystem = %q, want the trimmed SourceRef.SourceSystem to win over CollectorKind %q",
			intent.SourceSystem, "gitlab_ci")
	}
}

// TestBuildReducerIntentFromDeploymentAndEnvironmentEvidence proves a
// generation carrying only deployment events or only environment
// observations still triggers the correlation intent, so the CI/CD read
// models (cicd_deployments_current, cicd_runs_current environment) are
// populated (#12257), and that a run or artifact stays the preferred anchor.
func TestBuildReducerIntentFromDeploymentAndEnvironmentEvidence(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		facts  []facts.Envelope
		wantID string
	}{
		{"deployment only", []facts.Envelope{{FactKind: facts.CICDDeploymentEventFactKind, FactID: "deploy-1"}}, "deploy-1"},
		{"environment only", []facts.Envelope{{FactKind: facts.CICDEnvironmentObservationFactKind, FactID: "env-1"}}, "env-1"},
		{"deployment then environment", []facts.Envelope{
			{FactKind: facts.CICDEnvironmentObservationFactKind, FactID: "env-2"},
			{FactKind: facts.CICDDeploymentEventFactKind, FactID: "deploy-2"},
		}, "deploy-2"},
		{"artifact beats deployment", []facts.Envelope{
			{FactKind: facts.CICDDeploymentEventFactKind, FactID: "deploy-3"},
			{FactKind: facts.CICDArtifactFactKind, FactID: "artifact-3"},
		}, "artifact-3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			intent, ok := BuildReducerIntent("scope-1", "gen-1", projectorintent.NewFactLookup(tc.facts))
			if !ok {
				t.Fatal("no intent queued")
			}
			if intent.Domain != reducer.DomainCICDRunCorrelation || intent.FactID != tc.wantID {
				t.Fatalf("intent = %+v, want ci_cd_run_correlation anchored on %s", intent, tc.wantID)
			}
		})
	}
}
