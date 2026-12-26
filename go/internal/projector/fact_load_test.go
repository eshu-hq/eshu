// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func unionLoadWork() ScopeGenerationWork {
	observed := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	return ScopeGenerationWork{
		Scope: scope.IngestionScope{
			ScopeID: "scope-8779", SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: "repo-8779",
		},
		Generation: scope.ScopeGeneration{
			GenerationID: "gen-delta", ScopeID: "scope-8779", ObservedAt: observed, IngestedAt: observed,
			Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		},
	}
}

// #8779: the union base id travels out of the load that built the overlay
// onto the generation Project receives; nothing re-resolves it.
func TestProjectionFactsProjectionGeneration(t *testing.T) {
	t.Parallel()
	claimed := unionLoadWork().Generation

	single, err := ProjectionFacts{}.ProjectionGeneration(claimed)
	if err != nil || single.DeltaUnionBaseGenerationID != "" || single.IsDelta {
		t.Fatalf("single-generation load = %+v, %v; want the claimed generation unchanged", single, err)
	}

	union, err := ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: DeltaUnionBaseFound}.ProjectionGeneration(claimed)
	if err != nil {
		t.Fatalf("union load error = %v, want nil", err)
	}
	if union.DeltaUnionBaseGenerationID != "gen-base" || !union.IsDelta || union.GenerationID != claimed.GenerationID {
		t.Fatalf("union load generation = %+v, want IsDelta and union base gen-base on %s", union, claimed.GenerationID)
	}

	if union.DeltaUnionChained {
		t.Fatalf("unchained union load generation = %+v, want DeltaUnionChained false", union)
	}
	// #8780: a chained delta (diffed over a prior delta) carries the mark to
	// the build_projection stage log; the claimed generation never does.
	chained, err := ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: DeltaUnionBaseFound, UnionChained: true}.
		ProjectionGeneration(claimed)
	if err != nil || !chained.DeltaUnionChained {
		t.Fatalf("chained union load generation = %+v, %v; want DeltaUnionChained", chained, err)
	}
	claimed.DeltaUnionChained = true
	if single, _ := (ProjectionFacts{}).ProjectionGeneration(claimed); single.DeltaUnionChained {
		t.Fatalf("single-generation load kept DeltaUnionChained: %+v", single)
	}

	if _, err := (ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: DeltaUnionScopeMismatch}).
		ProjectionGeneration(claimed); err == nil || !strings.Contains(err.Error(), string(DeltaUnionScopeMismatch)) {
		t.Fatalf("scope-mismatch union load error = %v, want a refusal naming %s", err, DeltaUnionScopeMismatch)
	}

	// Fast path: DeltaUnionFastPath with empty UnionBaseGenerationID succeeds
	// and marks IsDelta without setting DeltaUnionBaseGenerationID.
	fast, err := ProjectionFacts{
		UnionOutcome:   DeltaUnionFastPath,
		FastPath:       true,
		ProjectionMode: telemetry.DeltaProjectionModeFastPath,
	}.ProjectionGeneration(claimed)
	if err != nil {
		t.Fatalf("fast-path ProjectionGeneration error = %v, want nil", err)
	}
	if !fast.IsDelta || fast.DeltaUnionBaseGenerationID != "" {
		t.Fatalf("fast-path generation = %+v, want IsDelta=true and empty DeltaUnionBaseGenerationID", fast)
	}

	// Cross-file fallback and rebuild outcomes with a base generation succeed.
	for _, outcome := range []DeltaUnionOutcome{DeltaUnionCrossFileFallback, DeltaUnionRebuild} {
		gen, err := ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: outcome}.ProjectionGeneration(claimed)
		if err != nil || !gen.IsDelta || gen.DeltaUnionBaseGenerationID != "gen-base" {
			t.Fatalf("outcome %q ProjectionGeneration = (%+v, %v), want IsDelta over gen-base", outcome, gen, err)
		}
	}

	// Scope mismatch without a union base (fast-path refusal) still fails closed.
	if _, err := (ProjectionFacts{UnionOutcome: DeltaUnionScopeMismatch}).ProjectionGeneration(claimed); err == nil {
		t.Fatal("scope-mismatch without union base error = nil, want refusal")
	}
}

func TestRequiresDeltaUnionForCrossFileCanonical(t *testing.T) {
	t.Parallel()

	repoEnv := func(changed, deleted []any) facts.Envelope {
		return facts.Envelope{
			FactKind: "repository",
			Payload: map[string]any{
				"repo_id":                      "repo-1",
				"delta_generation":             true,
				"delta_relative_paths":         changed,
				"delta_deleted_relative_paths": deleted,
			},
		}
	}
	entityEnv := func(rel, entityType string) facts.Envelope {
		return facts.Envelope{
			FactKind: "content_entity",
			Payload: map[string]any{
				"relative_path": rel,
				"entity_type":   entityType,
				"entity_name":   "x",
			},
		}
	}

	cases := []struct {
		name  string
		facts []facts.Envelope
		want  bool
	}{
		{
			name: "plain go modify and delete stays fast path",
			facts: []facts.Envelope{
				repoEnv([]any{"pkg/a.go"}, []any{"pkg/old.go"}),
				entityEnv("pkg/a.go", "Function"),
			},
			want: false,
		},
		{
			name: "modified non-helm non-flux yaml stays fast path",
			facts: []facts.Envelope{
				repoEnv([]any{"config/app.yaml"}, nil),
				entityEnv("config/app.yaml", "K8sResource"),
			},
			want: false,
		},
		{
			name: "deleted yaml triggers flux safety fallback",
			facts: []facts.Envelope{
				repoEnv(nil, []any{"deploy/sync.yaml"}),
			},
			want: true,
		},
		{
			name: "deleted yml triggers flux safety fallback",
			facts: []facts.Envelope{
				repoEnv(nil, []any{"deploy/sync.YML"}),
			},
			want: true,
		},
		{
			name: "modified helm values.yaml triggers fallback",
			facts: []facts.Envelope{
				repoEnv([]any{"charts/app/values-prod.yaml"}, nil),
			},
			want: true,
		},
		{
			name: "modified helm template tpl triggers fallback",
			facts: []facts.Envelope{
				repoEnv([]any{"templates/_helpers.tpl"}, nil),
			},
			want: true,
		},
		{
			name: "deleted helm template yaml triggers fallback",
			facts: []facts.Envelope{
				repoEnv(nil, []any{"charts/web/templates/deploy.yaml"}),
			},
			want: true,
		},
		{
			name: "helm entity kind triggers fallback",
			facts: []facts.Envelope{
				repoEnv([]any{"chart/foo.txt"}, nil),
				entityEnv("chart/foo.txt", "HelmTemplateValueUsage"),
			},
			want: true,
		},
		{
			name: "flux entity kind triggers fallback",
			facts: []facts.Envelope{
				repoEnv([]any{"clusters/prod/kustomization.yaml"}, nil),
				entityEnv("clusters/prod/kustomization.yaml", "FluxKustomization"),
			},
			want: true,
		},
		{
			name: "snake_case flux entity kind triggers fallback",
			facts: []facts.Envelope{
				repoEnv([]any{"clusters/prod/repo.yaml"}, nil),
				entityEnv("clusters/prod/repo.yaml", "flux_git_repository"),
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RequiresDeltaUnionForCrossFileCanonical(tc.facts); got != tc.want {
				t.Fatalf("RequiresDeltaUnionForCrossFileCanonical() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestServiceProjectsDeltaWithUnionBaseFromLoad(t *testing.T) {
	t.Parallel()
	runner := &stubProjectionRunner{}
	sink := &stubProjectorWorkSink{}
	service := Service{
		PollInterval:       time.Millisecond,
		WorkSource:         &stubProjectorWorkSource{workItems: []ScopeGenerationWork{unionLoadWork()}},
		FactStore:          &stubFactStore{unionBase: "gen-base", unionOutcome: DeltaUnionBaseFound},
		Runner:             runner,
		WorkSink:           sink,
		DeltaBaselineFence: &fakeDeltaBaselineFence{},
		WriteMarker:        &fakeWriteMarker{},
		Wait:               func(context.Context, time.Duration) error { return context.Canceled },
	}
	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if runner.runCalls != 1 || sink.ackCalls != 1 {
		t.Fatalf("project calls = %d, ack calls = %d; want 1 and 1", runner.runCalls, sink.ackCalls)
	}
	if got := runner.lastGeneration; got.DeltaUnionBaseGenerationID != "gen-base" || !got.IsDelta {
		t.Fatalf("Project generation = %+v, want IsDelta with union base gen-base", got)
	}
}

func TestServiceFailsUnprojectableUnionLoadBeforeProject(t *testing.T) {
	t.Parallel()
	runner := &stubProjectionRunner{}
	sink := &stubProjectorWorkSink{}
	marker := &fakeWriteMarker{}
	service := Service{
		PollInterval:       time.Millisecond,
		WorkSource:         &stubProjectorWorkSource{workItems: []ScopeGenerationWork{unionLoadWork()}},
		FactStore:          &stubFactStore{unionBase: "gen-base", unionOutcome: DeltaUnionScopeMismatch},
		Runner:             runner,
		WorkSink:           sink,
		DeltaBaselineFence: &fakeDeltaBaselineFence{},
		WriteMarker:        marker,
		Wait:               func(context.Context, time.Duration) error { return context.Canceled },
	}
	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if runner.runCalls != 0 || sink.failCalls != 1 || sink.ackCalls != 0 || marker.calls != 0 {
		t.Fatalf("project=%d fail=%d ack=%d write-marks=%d, want 0, 1, 0, 0 (refused before any write)",
			runner.runCalls, sink.failCalls, sink.ackCalls, marker.calls)
	}
	if sink.failedWith == nil || !strings.Contains(sink.failedWith.Error(), string(DeltaUnionScopeMismatch)) {
		t.Fatalf("failed with %v, want the scope-mismatch refusal", sink.failedWith)
	}
}
