// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestProjectionFactsProjectionGenerationAndContext(t *testing.T) {
	t.Parallel()

	baseGen := scope.ScopeGeneration{GenerationID: "gen-d1", ScopeID: "s1"}

	// FastPath via boolean flag and via UnionOutcome independently.
	for _, pf := range []ProjectionFacts{
		{FastPath: true, UnionChained: true},
		{UnionOutcome: DeltaUnionFastPath, UnionChained: false},
	} {
		got, err := pf.ProjectionGeneration(baseGen)
		if err != nil || !got.IsDelta || got.DeltaUnionBaseGenerationID != "" || got.DeltaUnionChained != pf.UnionChained {
			t.Fatalf("ProjectionGeneration(%+v) = (%+v, %v)", pf, got, err)
		}
	}

	// FastPath with non-empty UnionBaseGenerationID must fail closed.
	if _, err := (ProjectionFacts{FastPath: true, UnionBaseGenerationID: "gen-base"}).ProjectionGeneration(baseGen); err == nil {
		t.Fatal("fast path with union base must return error")
	}

	// Empty base with scope mismatch fails; empty base with other outcome passes non-delta.
	if _, err := (ProjectionFacts{UnionOutcome: DeltaUnionScopeMismatch}).ProjectionGeneration(baseGen); err == nil {
		t.Fatal("scope mismatch must return error")
	}
	plainIn := baseGen
	plainIn.DeltaUnionChained = true
	plain, err := (ProjectionFacts{}).ProjectionGeneration(plainIn)
	if err != nil || plain.IsDelta || plain.DeltaUnionChained {
		t.Fatalf("empty ProjectionGeneration = (%+v, %v), want non-delta unchained nil err", plain, err)
	}

	// Non-empty base with non-projectable outcome fails; projectable outcomes pass.
	if _, err := (ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: DeltaUnionResolveFailed}).ProjectionGeneration(baseGen); err == nil {
		t.Fatal("non-projectable outcome with base must fail")
	}
	for _, outcome := range []DeltaUnionOutcome{DeltaUnionBaseFound, DeltaUnionCrossFileFallback, DeltaUnionRebuild} {
		got, err := (ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: outcome, UnionChained: true}).ProjectionGeneration(baseGen)
		if err != nil || !got.IsDelta || got.DeltaUnionBaseGenerationID != "gen-base" || !got.DeltaUnionChained {
			t.Fatalf("ProjectionGeneration(outcome=%q) = (%+v, %v)", outcome, got, err)
		}
	}

	// EffectiveProjectionMode covers explicit mode, FastPath, each outcome, and default.
	if got := (ProjectionFacts{ProjectionMode: "custom"}).EffectiveProjectionMode(); got != "custom" {
		t.Fatalf("explicit ProjectionMode = %q, want custom", got)
	}
	if got := (ProjectionFacts{FastPath: true}).EffectiveProjectionMode(); got != telemetry.DeltaProjectionModeFastPath {
		t.Fatalf("FastPath mode = %q", got)
	}
	if got := (ProjectionFacts{UnionOutcome: DeltaUnionFastPath}).EffectiveProjectionMode(); got != telemetry.DeltaProjectionModeFastPath {
		t.Fatalf("DeltaUnionFastPath mode = %q", got)
	}
	if got := (ProjectionFacts{UnionOutcome: DeltaUnionCrossFileFallback}).EffectiveProjectionMode(); got != telemetry.DeltaProjectionModeUnionCrossFileFallback {
		t.Fatalf("CrossFileFallback mode = %q", got)
	}
	for _, outcome := range []DeltaUnionOutcome{DeltaUnionRebuild, DeltaUnionBaseFound} {
		if got := (ProjectionFacts{UnionOutcome: outcome}).EffectiveProjectionMode(); got != telemetry.DeltaProjectionModeUnionRebuild {
			t.Fatalf("mode(%q) = %q", outcome, got)
		}
	}
	if got := (ProjectionFacts{UnionOutcome: DeltaUnionResolveFailed}).EffectiveProjectionMode(); got != "" {
		t.Fatalf("default mode = %q, want empty", got)
	}

	// WithProjectionContext returns original ctx only when both mode and bases are empty.
	ctx := context.Background()
	if got := (ProjectionFacts{}).WithProjectionContext(ctx); got != ctx {
		t.Fatal("empty ProjectionFacts should return original ctx")
	}
	withBaseOnly := (ProjectionFacts{UnionBaseGenerationIDs: []string{"gen-f"}}).WithProjectionContext(ctx)
	dctx := runtime.DeltaProjectionContextFrom(withBaseOnly)
	if len(dctx.BaseGenerationIDs) != 1 || dctx.BaseGenerationIDs[0] != "gen-f" {
		t.Fatalf("DeltaProjectionContextFrom(base-only) = %+v", dctx)
	}
	withModeOnly := (ProjectionFacts{FastPath: true}).WithProjectionContext(ctx)
	dctx = runtime.DeltaProjectionContextFrom(withModeOnly)
	if dctx.Mode != telemetry.DeltaProjectionModeFastPath {
		t.Fatalf("DeltaProjectionContextFrom(mode-only) = %+v", dctx)
	}
}

func TestRequiresDeltaUnionForCrossFileCanonicalAllBranches(t *testing.T) {
	t.Parallel()

	// Negative baseline: ordinary Go edit does not trigger cross-file fallback.
	if RequiresDeltaUnionForCrossFileCanonical([]facts.Envelope{
		{FactKind: "repository", Payload: map[string]any{
			"delta_generation":             true,
			"local_path":                   "/repo",
			"delta_relative_paths":         []any{"main.go", ".", "templates/readme.md", "values.json", "other/helper.tpl"},
			"delta_deleted_relative_paths": []any{"old.go"},
		}},
		{FactKind: "content_entity", Payload: map[string]any{"entity_type": "Function", "relative_path": "main.go"}},
		{FactKind: "content_entity", Payload: map[string]any{"entity_type": "   ", "relative_path": "main.go"}},
		{FactKind: "file", Payload: map[string]any{"relative_path": "main.go"}},
		{FactKind: "file", IsTombstone: true, Payload: map[string]any{"relative_path": "old.go"}},
		{FactKind: "parsed_file_data", Payload: map[string]any{"relative_path": "main.go"}},
		{FactKind: "content", Payload: map[string]any{"content_path": "main.go"}},
		{FactKind: "content", IsTombstone: true, Payload: map[string]any{"content_path": "old.go"}},
	}) {
		t.Fatal("ordinary Go delta should not require cross-file union")
	}

	positiveCases := []struct {
		name string
		envs []facts.Envelope
	}{
		{
			name: "repo values.yaml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"charts/app/values.yaml"}}}},
		},
		{
			name: "repo values-prod.yml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"values-prod.yml"}}}},
		},
		{
			name: "repo Chart.yaml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"Chart.yaml"}}}},
		},
		{
			name: "repo Chart.yml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"Chart.yml"}}}},
		},
		{
			name: "repo top-level templates/*.tpl",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"templates/_helpers.tpl"}}}},
		},
		{
			name: "repo nested templates/*.tpl",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"charts/web/templates/_helpers.tpl"}}}},
		},
		{
			name: "repo nested templates/*.yaml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"charts/web/templates/deploy.yaml"}}}},
		},
		{
			name: "repo deleted yaml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_deleted_relative_paths": []any{"k8s/flux.yml"}}}},
		},
		{
			name: "repo deleted helm template",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_deleted_relative_paths": []any{"templates/a.tpl"}}}},
		},
		{
			name: "deltaScope changed helm",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{
				"delta_generation": true, "local_path": "/repo", "delta_relative_paths": []any{"Chart.yaml"},
			}}},
		},
		{
			name: "deltaScope deleted yaml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{
				"delta_generation": true, "local_path": "/repo", "delta_deleted_relative_paths": []any{"app.yaml"},
			}}},
		},
		{
			name: "content_entity flux type",
			envs: []facts.Envelope{{FactKind: "content_entity", Payload: map[string]any{"entity_type": "FluxKustomization", "relative_path": "a.go"}}},
		},
		{
			name: "content_entity helm type",
			envs: []facts.Envelope{{FactKind: "content_entity", Payload: map[string]any{"entity_type": "helm_value_definition", "relative_path": "a.go"}}},
		},
		{
			name: "content_entity helm path",
			envs: []facts.Envelope{{FactKind: "content_entity", Payload: map[string]any{"entity_type": "Function", "relative_path": "charts/app/values.yaml"}}},
		},
		{
			name: "file helm path",
			envs: []facts.Envelope{{FactKind: "file", Payload: map[string]any{"relative_path": "templates/svc.yml"}}},
		},
		{
			name: "parsed_file_data helm path",
			envs: []facts.Envelope{{FactKind: "parsed_file_data", Payload: map[string]any{"relative_path": "Chart.yaml"}}},
		},
		{
			name: "content helm path",
			envs: []facts.Envelope{{FactKind: "content", Payload: map[string]any{"content_path": "values.yaml"}}},
		},
		{
			name: "file tombstone yaml",
			envs: []facts.Envelope{{FactKind: "file", IsTombstone: true, Payload: map[string]any{"relative_path": "flux/sync.yaml"}}},
		},
		{
			name: "repo modified non-Helm yaml (Flux CR removal / Atlantis)",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"clusters/prod/flux-sync.yaml"}}}},
		},
		{
			name: "repo modified non-Helm yml",
			envs: []facts.Envelope{{FactKind: "repository", Payload: map[string]any{"delta_relative_paths": []any{"atlantis.yml"}}}},
		},
		{
			name: "file modified non-Helm yaml",
			envs: []facts.Envelope{{FactKind: "file", Payload: map[string]any{"relative_path": "clusters/prod/flux-sync.yaml"}}},
		},
		{
			name: "content modified non-Helm yaml",
			envs: []facts.Envelope{{FactKind: "content", Payload: map[string]any{"content_path": "clusters/prod/flux-sync.yml"}}},
		},
		{
			name: "content_entity modified non-Helm yaml",
			envs: []facts.Envelope{{FactKind: "content_entity", Payload: map[string]any{"entity_type": "Function", "relative_path": "clusters/prod/flux-sync.yaml"}}},
		},
		{
			name: "content tombstone yml",
			envs: []facts.Envelope{{FactKind: "content", IsTombstone: true, Payload: map[string]any{"content_path": "flux/sync.yml"}}},
		},
	}
	for _, tc := range positiveCases {
		if !RequiresDeltaUnionForCrossFileCanonical(tc.envs) {
			t.Fatalf("%s: RequiresDeltaUnionForCrossFileCanonical() = false, want true", tc.name)
		}
	}
}

type stubPresenceRunner struct {
	present        bool
	err            error
	calls          int
	runCalls       int
	lastGeneration scope.ScopeGeneration
}

func (r *stubPresenceRunner) Project(_ context.Context, _ scope.IngestionScope, gen scope.ScopeGeneration, _ []facts.Envelope) (runtime.Result, error) {
	r.runCalls++
	r.lastGeneration = gen
	return runtime.Result{}, nil
}

func (r *stubPresenceRunner) HasLiveRepository(context.Context, string) (bool, error) {
	r.calls++
	return r.present, r.err
}

type stubFullUnionStore struct {
	loaded ProjectionFacts
	full   ProjectionFacts
	err    error
	calls  int
}

func (s *stubFullUnionStore) LoadProjectionFacts(context.Context, ScopeGenerationWork) (ProjectionFacts, error) {
	return s.loaded, nil
}

func (s *stubFullUnionStore) LoadProjectionFactsFullUnion(context.Context, ScopeGenerationWork) (ProjectionFacts, error) {
	s.calls++
	return s.full, s.err
}

func TestResolveFastPathGraphFallback(t *testing.T) {
	t.Parallel()

	work := ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "s1", Metadata: map[string]string{"repo_id": "repository:r_1"}},
		Generation: scope.ScopeGeneration{GenerationID: "gen-d1"},
	}
	fastLoaded := ProjectionFacts{FastPath: true, UnionOutcome: DeltaUnionFastPath}
	fullLoaded := ProjectionFacts{UnionBaseGenerationID: "gen-f", UnionOutcome: DeltaUnionBaseFound}

	// Present repo keeps fast path.
	runnerPresent := &stubPresenceRunner{present: true}
	store := &stubFullUnionStore{full: fullLoaded}
	got, err := ResolveFastPathGraphFallback(context.Background(), work, fastLoaded, runnerPresent, store, nil)
	if err != nil || !got.FastPath || store.calls != 0 || runnerPresent.calls != 1 {
		t.Fatalf("present repo = (%+v, %v, store=%d, runner=%d)", got, err, store.calls, runnerPresent.calls)
	}

	// Absent repo logs structured info and falls back to full union.
	var absentLogs bytes.Buffer
	absentLogger := slog.New(slog.NewTextHandler(&absentLogs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	runnerAbsent := &stubPresenceRunner{present: false}
	store2 := &stubFullUnionStore{full: fullLoaded}
	got, err = ResolveFastPathGraphFallback(context.Background(), work, fastLoaded, runnerAbsent, store2, absentLogger)
	if err != nil || got.FastPath || got.UnionOutcome != DeltaUnionBaseFound || store2.calls != 1 {
		t.Fatalf("absent repo = (%+v, %v, store=%d)", got, err, store2.calls)
	}
	if !strings.Contains(absentLogs.String(), "projector.delta_fast_path.graph_absent_fallback") {
		t.Fatalf("absent fallback missing structured log, got:\n%s", absentLogs.String())
	}

	// Probe error with active context logs structured warning and falls back to full union.
	var probeErrLogs bytes.Buffer
	probeErrLogger := slog.New(slog.NewTextHandler(&probeErrLogs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	runnerErr := &stubPresenceRunner{err: errors.New("probe err")}
	store3 := &stubFullUnionStore{full: fullLoaded}
	got, err = ResolveFastPathGraphFallback(context.Background(), work, fastLoaded, runnerErr, store3, probeErrLogger)
	if err != nil || got.FastPath || store3.calls != 1 {
		t.Fatalf("probe err fallback = (%+v, %v, store=%d)", got, err, store3.calls)
	}
	if !strings.Contains(probeErrLogs.String(), "projector.delta_fast_path.graph_probe_fallback") {
		t.Fatalf("probe error fallback missing structured warn log, got:\n%s", probeErrLogs.String())
	}

	// Canceled context returns the probe error directly without falling back.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	storeCanceled := &stubFullUnionStore{full: fullLoaded}
	if _, err := ResolveFastPathGraphFallback(canceledCtx, work, fastLoaded, runnerErr, storeCanceled, probeErrLogger); err == nil || storeCanceled.calls != 0 {
		t.Fatalf("canceled probe = (err=%v, store=%d), want error and 0 fallback calls", err, storeCanceled.calls)
	}

	// Non-fast-path, empty repo_id, or nil logger edge cases.
	store4 := &stubFullUnionStore{full: fullLoaded}
	got, err = ResolveFastPathGraphFallback(context.Background(), work, fullLoaded, runnerAbsent, store4, nil)
	if err != nil || store4.calls != 0 || got.UnionOutcome != DeltaUnionBaseFound {
		t.Fatalf("non-fast-path = (%+v, %v, store=%d)", got, err, store4.calls)
	}
	emptyRepoWork := work
	emptyRepoWork.Scope.Metadata = map[string]string{"repo_id": "  "}
	if got, err = ResolveFastPathGraphFallback(context.Background(), emptyRepoWork, fastLoaded, runnerAbsent, store4, nil); err != nil || !got.FastPath || store4.calls != 0 {
		t.Fatalf("empty repo_id = (%+v, %v, store=%d)", got, err, store4.calls)
	}
	if got, err = ResolveFastPathGraphFallback(context.Background(), work, fastLoaded, runnerAbsent, store4, nil); err != nil || got.FastPath || store4.calls != 1 {
		t.Fatalf("nil logger absent fallback = (%+v, %v, store=%d)", got, err, store4.calls)
	}
	if got, err = ResolveFastPathGraphFallback(context.Background(), work, fastLoaded, runnerErr, store4, nil); err != nil || got.FastPath || store4.calls != 2 {
		t.Fatalf("nil logger probe err fallback = (%+v, %v, store=%d)", got, err, store4.calls)
	}
}

func unionLoadWork() ScopeGenerationWork {
	observed := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	return ScopeGenerationWork{
		Scope: scope.IngestionScope{
			ScopeID: "scope-8779", SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: "repo-8779",
			Metadata: map[string]string{"repo_id": "repository:r_8779"},
		},
		Generation: scope.ScopeGeneration{
			GenerationID: "gen-delta", ScopeID: "scope-8779", ObservedAt: observed, IngestedAt: observed,
			Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		},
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

func TestServiceRunFastPathGraphFallback(t *testing.T) {
	t.Parallel()

	fastLoaded := ProjectionFacts{FastPath: true, UnionOutcome: DeltaUnionFastPath}
	fullLoaded := ProjectionFacts{UnionBaseGenerationID: "gen-base", UnionOutcome: DeltaUnionBaseFound}

	t.Run("live repository stays on fast path", func(t *testing.T) {
		t.Parallel()
		runner := &stubPresenceRunner{present: true}
		store := &stubFullUnionStore{loaded: fastLoaded, full: fullLoaded}
		sink := &stubProjectorWorkSink{}
		service := Service{
			PollInterval:       time.Millisecond,
			WorkSource:         &stubProjectorWorkSource{workItems: []ScopeGenerationWork{unionLoadWork()}},
			FactStore:          store,
			Runner:             runner,
			WorkSink:           sink,
			DeltaBaselineFence: &fakeDeltaBaselineFence{},
			WriteMarker:        &fakeWriteMarker{},
			Wait:               func(context.Context, time.Duration) error { return context.Canceled },
		}
		if err := service.Run(context.Background()); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if store.calls != 0 || runner.runCalls != 1 || sink.ackCalls != 1 {
			t.Fatalf("fallback=%d project=%d ack=%d, want 0, 1, 1", store.calls, runner.runCalls, sink.ackCalls)
		}
		if !runner.lastGeneration.IsDelta || runner.lastGeneration.DeltaUnionBaseGenerationID != "" {
			t.Fatalf("generation = %+v, want fast-path IsDelta with empty union base", runner.lastGeneration)
		}
	})

	t.Run("wiped graph reloads full union and propagates base generation", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		runner := &stubPresenceRunner{present: false}
		store := &stubFullUnionStore{loaded: fastLoaded, full: fullLoaded}
		sink := &stubProjectorWorkSink{}
		service := Service{
			PollInterval:       time.Millisecond,
			WorkSource:         &stubProjectorWorkSource{workItems: []ScopeGenerationWork{unionLoadWork()}},
			FactStore:          store,
			Runner:             runner,
			WorkSink:           sink,
			DeltaBaselineFence: &fakeDeltaBaselineFence{},
			WriteMarker:        &fakeWriteMarker{},
			Logger:             slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
			Wait:               func(context.Context, time.Duration) error { return context.Canceled },
		}
		if err := service.Run(context.Background()); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if store.calls != 1 || runner.runCalls != 1 || sink.ackCalls != 1 {
			t.Fatalf("fallback=%d project=%d ack=%d, want 1, 1, 1", store.calls, runner.runCalls, sink.ackCalls)
		}
		if !runner.lastGeneration.IsDelta || runner.lastGeneration.DeltaUnionBaseGenerationID != "gen-base" {
			t.Fatalf("generation = %+v, want IsDelta with union base gen-base", runner.lastGeneration)
		}
		if !strings.Contains(logs.String(), "projector.delta_fast_path.graph_absent_fallback") {
			t.Fatalf("expected structured fallback log, got:\n%s", logs.String())
		}
	})
}

func TestDeltaBaselineOutcomeCountedAndRefused(t *testing.T) {
	t.Parallel()

	for _, o := range []DeltaBaselineOutcome{
		DeltaBaselineRefusedActiveDiffers, DeltaBaselineRefusedNoActive, DeltaBaselineRefusedBaseMissing,
	} {
		if !o.Refused() || !o.counted() {
			t.Fatalf("%q: Refused=%v counted=%v, want true/true", o, o.Refused(), o.counted())
		}
	}
	for _, o := range []DeltaBaselineOutcome{DeltaBaselineFull, DeltaBaselineTargetMissing, DeltaBaselineTargetSuperseded} {
		if o.Refused() || o.counted() {
			t.Fatalf("%q: Refused=%v counted=%v, want false/false", o, o.Refused(), o.counted())
		}
	}
	// RecordDeltaBaselineFence with non-nil instruments whose counter is nil must not panic.
	RecordDeltaBaselineFence(context.Background(), &telemetry.Instruments{}, "preflight", DeltaBaselineMatched)

	// Exercise recordLoadDuration nil-safety and real recording.
	pf := ProjectionFacts{FastPath: true}
	pf.recordLoadDuration(context.Background(), nil, time.Millisecond)
	pf.recordLoadDuration(context.Background(), &telemetry.Instruments{}, time.Millisecond)
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	pf.recordLoadDuration(context.Background(), instruments, 5*time.Millisecond)
	(ProjectionFacts{}).recordLoadDuration(context.Background(), instruments, 5*time.Millisecond)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	var fastPathSamples, totalSamples uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_projector_delta_projection_duration_seconds" {
				if hist, ok := m.Data.(metricdata.Histogram[float64]); ok {
					for _, dp := range hist.DataPoints {
						totalSamples += dp.Count
						if val, ok := dp.Attributes.Value("mode"); ok && val.AsString() == telemetry.DeltaProjectionModeFastPath {
							fastPathSamples += dp.Count
						}
					}
				}
			}
		}
	}
	if totalSamples != 1 || fastPathSamples != 1 {
		t.Fatalf("recordLoadDuration samples = (total=%d, fast_path=%d), want (1, 1)", totalSamples, fastPathSamples)
	}
	if got := payloadStringList(map[string]any{"k": []string{"a"}}, "k"); len(got) != 1 || got[0] != "a" {
		t.Fatalf("payloadStringList([]string) = %v", got)
	}
	if got := payloadStringList(map[string]any{"k": nil}, "k"); got != nil {
		t.Fatalf("payloadStringList(nil) = %v", got)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if projectorClaimCanceled(context.Background(), context.Canceled) {
		t.Fatal("projectorClaimCanceled(active ctx, Canceled) = true, want false")
	}
	if projectorClaimCanceled(canceledCtx, errors.New("other")) {
		t.Fatal("projectorClaimCanceled(canceled ctx, other) = true, want false")
	}
	if !projectorClaimCanceled(canceledCtx, context.Canceled) {
		t.Fatal("projectorClaimCanceled(canceled ctx, Canceled) = false, want true")
	}
	if !projectorClaimCanceled(canceledCtx, context.DeadlineExceeded) {
		t.Fatal("projectorClaimCanceled(canceled ctx, DeadlineExceeded) = false, want true")
	}
}
