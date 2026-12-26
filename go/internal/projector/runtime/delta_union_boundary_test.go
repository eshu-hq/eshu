// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The #8779 negative cases for the projection fact boundary. Accepting a
// delta's union base (#7797) must not widen the boundary to any generation or
// any scope: a fact from a third generation, or from another scope, still
// fails the whole projection before any write. The production union read can
// only deliver delta and base rows, so these inputs are built here, one layer
// below the live proof in storage/postgres/delta_union_projection_live_test.go.

const (
	boundaryScopeID    = "git-repository-scope:boundary-8779"
	boundaryDeltaGenID = "gen-8779-delta-b"
	boundaryThirdGenID = "gen-8779-third-c"
	boundaryBaseGenID  = "gen-8779-base-a"
)

func boundaryDeltaScope() scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       boundaryScopeID,
		SourceSystem:  "git",
		ScopeKind:     scope.KindRepository,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  "repo-8779",
		Metadata:      map[string]string{"repo_id": "repo-8779"},
	}
}

func boundaryDeltaGeneration() scope.ScopeGeneration {
	observed := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	return scope.ScopeGeneration{
		GenerationID:           boundaryDeltaGenID,
		ScopeID:                boundaryScopeID,
		ObservedAt:             observed,
		IngestedAt:             observed,
		Status:                 scope.GenerationStatusPending,
		TriggerKind:            scope.TriggerKindSnapshot,
		IsDelta:                true,
		DeltaBaselineCommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa8779",
	}
}

// boundaryDeltaRepositoryFact is the delta's own repository fact.
func boundaryDeltaRepositoryFact() facts.Envelope {
	return facts.Envelope{
		FactID:        "fact-8779-delta-repo",
		ScopeID:       boundaryScopeID,
		GenerationID:  boundaryDeltaGenID,
		FactKind:      "repository",
		StableFactKey: "repository:repo-8779",
		ObservedAt:    time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"graph_id": "repo-8779", "graph_kind": "repository", "name": "boundary-8779",
			"repo_id": "repo-8779", "delta_generation": true,
			"delta_relative_paths": []any{"keep.go"}, "delta_deleted_relative_paths": []any{},
		},
		SourceRef: facts.Ref{SourceSystem: "git", FactKey: "fact-8779-delta-repo"},
	}
}

// boundaryFileFact is a file fact for keep.go under the given scope and
// generation.
func boundaryFileFact(factID, scopeID, generationID string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       scopeID,
		GenerationID:  generationID,
		FactKind:      "file",
		StableFactKey: "file:repo-8779:keep.go",
		ObservedAt:    time.Date(2026, time.October, 22, 12, 0, 1, 0, time.UTC),
		Payload: map[string]any{
			"graph_id": "repo-8779:keep.go", "graph_kind": "file", "repo_id": "repo-8779",
			"relative_path": "keep.go", "is_dependency": false,
		},
		SourceRef: facts.Ref{SourceSystem: "git", FactKey: factID},
	}
}

func TestProjectRejectsThirdGenerationFactInDeltaProjection(t *testing.T) {
	t.Parallel()
	assertBoundaryRejects(t, boundaryFileFact("fact-8779-third-c", boundaryScopeID, boundaryThirdGenID),
		"fact-8779-third-c", boundaryThirdGenID)
}

// With the union base named, a third generation is still rejected: the
// boundary widens to exactly {delta, base}. The error names the accepted base
// so an operator can see the union was in play without the stage log.
func TestProjectRejectsThirdGenerationFactWithUnionBaseSet(t *testing.T) {
	t.Parallel()
	generation := boundaryDeltaGeneration()
	generation.DeltaUnionBaseGenerationID = boundaryBaseGenID
	assertProjectRejects(t, generation,
		[]facts.Envelope{boundaryDeltaRepositoryFact(), boundaryFileFact("fact-8779-third-c", boundaryScopeID, boundaryThirdGenID)},
		"fact-8779-third-c", boundaryThirdGenID, `union base "`+boundaryBaseGenID+`"`)
}

// A base fact is accepted when the generation names that base as its union
// base, and only then (the committed RED covers the unnamed case).
func TestProjectAcceptsUnionBaseFact(t *testing.T) {
	t.Parallel()
	generation := boundaryDeltaGeneration()
	generation.DeltaUnionBaseGenerationID = boundaryBaseGenID
	runtime := Runtime{CanonicalWriter: &recordingCanonicalWriter{}, ContentWriter: &recordingContentWriter{}, IntentWriter: &recordingIntentWriter{}}
	if _, err := runtime.Project(context.Background(), boundaryDeltaScope(), generation,
		[]facts.Envelope{boundaryDeltaRepositoryFact(), boundaryFileFact("fact-8779-base-a", boundaryScopeID, boundaryBaseGenID)}); err != nil {
		t.Fatalf("Project(delta + its union base fact) error = %v, want nil", err)
	}
	generation.DeltaUnionBaseGenerationID = ""
	assertProjectRejects(t, generation,
		[]facts.Envelope{boundaryDeltaRepositoryFact(), boundaryFileFact("fact-8779-base-a", boundaryScopeID, boundaryBaseGenID)},
		"fact-8779-base-a", boundaryBaseGenID)
}

// A union base on a non-delta generation, or naming the generation itself, is
// a programming error and fails before any fact is read.
func TestProjectRejectsMisusedUnionBase(t *testing.T) {
	t.Parallel()
	nonDelta := boundaryDeltaGeneration()
	nonDelta.IsDelta = false
	nonDelta.DeltaUnionBaseGenerationID = boundaryBaseGenID
	assertProjectRejects(t, nonDelta, []facts.Envelope{boundaryDeltaRepositoryFact()},
		"delta_union_base_generation_id", boundaryBaseGenID)

	self := boundaryDeltaGeneration()
	self.DeltaUnionBaseGenerationID = boundaryDeltaGenID
	assertProjectRejects(t, self, []facts.Envelope{boundaryDeltaRepositoryFact()},
		"delta_union_base_generation_id", boundaryDeltaGenID)
}

// A union base with no delta_generation repository fact among the delta's own
// facts is the #7797 union_scope_mismatch shape: the overlay ran additively,
// so projecting it would run a full retract over a duplicated set. It must
// fail before any write.
func TestProjectRejectsUnionScopeMismatch(t *testing.T) {
	t.Parallel()
	generation := boundaryDeltaGeneration()
	generation.DeltaUnionBaseGenerationID = boundaryBaseGenID
	unmarked := boundaryDeltaRepositoryFact()
	unmarked.Payload = map[string]any{
		"graph_id": "repo-8779", "graph_kind": "repository", "name": "boundary-8779", "repo_id": "repo-8779",
	}
	assertProjectRejects(t, generation,
		[]facts.Envelope{unmarked, boundaryFileFact("fact-8779-base-a", boundaryScopeID, boundaryBaseGenID)},
		"delta_generation", boundaryBaseGenID)
}

func TestProjectRejectsForeignScopeFactInDeltaProjection(t *testing.T) {
	t.Parallel()
	assertBoundaryRejects(t, boundaryFileFact("fact-8779-foreign", "git-repository-scope:other", boundaryDeltaGenID),
		"fact-8779-foreign", "git-repository-scope:other")
}

// assertBoundaryRejects projects the delta's repository fact plus stray and
// requires a boundary error naming stray, with no canonical, content, or
// reducer write.
func assertBoundaryRejects(t *testing.T, stray facts.Envelope, wantFactID, wantForeign string) {
	t.Helper()
	assertProjectRejects(t, boundaryDeltaGeneration(),
		[]facts.Envelope{boundaryDeltaRepositoryFact(), stray}, wantFactID, wantForeign)
}

// assertProjectRejects projects input under generation and requires an error
// naming every want string, with no canonical, content, or reducer write.
func assertProjectRejects(t *testing.T, generation scope.ScopeGeneration, input []facts.Envelope, wants ...string) {
	t.Helper()
	canonicalWriter := &recordingCanonicalWriter{}
	contentWriter := &recordingContentWriter{}
	intentWriter := &recordingIntentWriter{}
	runtime := Runtime{CanonicalWriter: canonicalWriter, ContentWriter: contentWriter, IntentWriter: intentWriter}

	_, err := runtime.Project(context.Background(), boundaryDeltaScope(), generation, input)
	if err == nil {
		t.Fatalf("Project() error = nil, want a rejection naming %q", wants)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Project() error = %q, want it to name %q", err, want)
		}
	}
	if len(canonicalWriter.calls) != 0 || len(contentWriter.calls) != 0 || len(intentWriter.calls) != 0 {
		t.Fatalf("writes after a boundary rejection: canonical=%d content=%d intents=%d, want none",
			len(canonicalWriter.calls), len(contentWriter.calls), len(intentWriter.calls))
	}
}

func TestProjectSetsPurgeEntitiesForZeroEntityModifiedFileAndEmitsDeltaTelemetry(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	var logs bytes.Buffer
	contentWriter := &recordingContentWriter{}
	canonicalWriter := &recordingCanonicalWriter{}
	intentWriter := &recordingIntentWriter{}
	rt := Runtime{
		CanonicalWriter: canonicalWriter,
		ContentWriter:   contentWriter,
		IntentWriter:    intentWriter,
		Instruments:     instruments,
		Logger:          slog.New(slog.NewJSONHandler(&logs, nil)),
	}

	gen := boundaryDeltaGeneration()
	observed := gen.ObservedAt
	input := []facts.Envelope{
		boundaryDeltaRepositoryFact(),
		boundaryFileFact("fact-file-empty", boundaryScopeID, boundaryDeltaGenID),
		{
			FactID:        "fact-content-empty",
			ScopeID:       boundaryScopeID,
			GenerationID:  boundaryDeltaGenID,
			FactKind:      "content",
			StableFactKey: "content:repo-8779:keep.go",
			ObservedAt:    observed,
			Payload: map[string]any{
				"repo_id":      "repo-8779",
				"content_path": "keep.go",
				"content_body": "package main\n",
				"content_hash": "hash-empty",
			},
			SourceRef: facts.Ref{SourceSystem: "git", FactKey: "fact-content-empty"},
		},
		{
			FactID:        "fact-content-with-entity",
			ScopeID:       boundaryScopeID,
			GenerationID:  boundaryDeltaGenID,
			FactKind:      "content",
			StableFactKey: "content:repo-8779:populated.go",
			ObservedAt:    observed,
			Payload: map[string]any{
				"repo_id":      "repo-8779",
				"content_path": "populated.go",
				"content_body": "package main\nfunc Live() {}\n",
				"content_hash": "hash-pop",
			},
			SourceRef: facts.Ref{SourceSystem: "git", FactKey: "fact-content-with-entity"},
		},
		{
			FactID:        "fact-entity-live",
			ScopeID:       boundaryScopeID,
			GenerationID:  boundaryDeltaGenID,
			FactKind:      "content_entity",
			StableFactKey: "content_entity:repo-8779:populated.go:Live",
			ObservedAt:    observed,
			Payload: map[string]any{
				"repo_id":       "repo-8779",
				"entity_id":     "ent-live-1",
				"relative_path": "populated.go",
				"entity_type":   "Function",
				"entity_name":   "Live",
				"start_line":    2,
				"end_line":      2,
			},
			SourceRef: facts.Ref{SourceSystem: "git", FactKey: "fact-entity-live"},
		},
	}

	ctx := WithDeltaProjectionContext(context.Background(), DeltaProjectionContext{
		Mode: telemetry.DeltaProjectionModeFastPath,
	})
	if _, err := rt.Project(ctx, boundaryDeltaScope(), gen, input); err != nil {
		t.Fatalf("Project() error = %v, want nil", err)
	}
	if len(contentWriter.calls) != 1 {
		t.Fatalf("content write calls = %d, want 1", len(contentWriter.calls))
	}
	recordsByPath := map[string]bool{}
	for _, rec := range contentWriter.calls[0].Records {
		recordsByPath[rec.Path] = rec.PurgeEntities
	}
	if !recordsByPath["keep.go"] {
		t.Fatalf("keep.go PurgeEntities = false, want true for modified file with 0 entities")
	}
	if recordsByPath["populated.go"] {
		t.Fatalf("populated.go PurgeEntities = true, want false for file with emitted entities")
	}

	// Verify delta projection duration histogram recorded fast_path stages.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seenStages := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_projector_delta_projection_duration_seconds" {
				continue
			}
			hist := m.Data.(metricdata.Histogram[float64])
			for _, dp := range hist.DataPoints {
				mode, _ := dp.Attributes.Value("mode")
				stage, _ := dp.Attributes.Value("stage")
				if mode.AsString() == telemetry.DeltaProjectionModeFastPath {
					seenStages[stage.AsString()] = true
				}
			}
		}
	}
	for _, stage := range []string{
		telemetry.DeltaProjectionStageBuildProjection,
		telemetry.DeltaProjectionStageCanonicalWrite,
		telemetry.DeltaProjectionStageContentWrite,
	} {
		if !seenStages[stage] {
			t.Fatalf("missing eshu_dp_projector_delta_projection_duration_seconds for fast_path stage=%q (got %v)", stage, seenStages)
		}
	}

	// Verify structured log fields delta_projection_mode and facts_loaded.
	logText := logs.String()
	for _, want := range []string{`"delta_projection_mode":"fast_path"`, `"facts_loaded":5`} {
		if !strings.Contains(logText, want) {
			t.Fatalf("projector logs missing %s:\n%s", want, logText)
		}
	}

	// Non-delta runs (empty DeltaProjectionContext.Mode) must NOT record
	// delta projection duration samples even when Instruments are configured.
	readerNoDelta := sdkmetric.NewManualReader()
	instrumentsNoDelta, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(readerNoDelta)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	rtNoDelta := Runtime{
		CanonicalWriter: &recordingCanonicalWriter{},
		ContentWriter:   &recordingContentWriter{},
		IntentWriter:    &recordingIntentWriter{},
		Instruments:     instrumentsNoDelta,
	}
	if _, err := rtNoDelta.Project(context.Background(), boundaryDeltaScope(), gen, input); err != nil {
		t.Fatalf("Project(no delta mode) error = %v", err)
	}
	var rmNoDelta metricdata.ResourceMetrics
	if err := readerNoDelta.Collect(context.Background(), &rmNoDelta); err != nil {
		t.Fatalf("readerNoDelta.Collect: %v", err)
	}
	for _, sm := range rmNoDelta.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_projector_delta_projection_duration_seconds" {
				t.Fatalf("unexpected delta projection duration metric recorded when Mode is empty")
			}
		}
	}
}

func TestProjectAcceptsMultiLinkChainBaseGenerationsFromContext(t *testing.T) {
	t.Parallel()

	gen := boundaryDeltaGeneration()
	gen.DeltaUnionBaseGenerationID = boundaryBaseGenID
	const intermediateGenID = "gen-8779-mid-d1"
	ctx := WithDeltaProjectionContext(context.Background(), DeltaProjectionContext{
		Mode:              telemetry.DeltaProjectionModeUnionRebuild,
		BaseGenerationIDs: []string{boundaryBaseGenID, intermediateGenID},
	})
	rt := Runtime{
		CanonicalWriter: &recordingCanonicalWriter{},
		ContentWriter:   &recordingContentWriter{},
		IntentWriter:    &recordingIntentWriter{},
	}
	input := []facts.Envelope{
		boundaryDeltaRepositoryFact(),
		boundaryFileFact("fact-base", boundaryScopeID, boundaryBaseGenID),
		boundaryFileFact("fact-mid", boundaryScopeID, intermediateGenID),
	}
	if _, err := rt.Project(ctx, boundaryDeltaScope(), gen, input); err != nil {
		t.Fatalf("Project(multi-link chain) error = %v, want nil", err)
	}
	// A stray generation not in the chain is still rejected.
	stray := append(input, boundaryFileFact("fact-stray", boundaryScopeID, boundaryThirdGenID))
	if _, err := rt.Project(ctx, boundaryDeltaScope(), gen, stray); err == nil {
		t.Fatal("Project(stray generation outside chain) error = nil, want rejection")
	}
	// Context BaseGenerationIDs must NOT widen the boundary when the generation
	// itself is not a union projection (DeltaUnionBaseGenerationID == "").
	fastGen := boundaryDeltaGeneration()
	if _, err := rt.Project(ctx, boundaryDeltaScope(), fastGen, input); err == nil {
		t.Fatal("Project(fast-path generation with context BaseGenerationIDs and foreign facts) error = nil, want rejection")
	}
}

type probeCanonicalWriter struct {
	recordingCanonicalWriter
	present bool
	err     error
}

func (w *probeCanonicalWriter) HasLiveRepository(context.Context, string) (bool, error) {
	return w.present, w.err
}

func TestRuntimeHasLiveRepositoryFallbackAndDelegation(t *testing.T) {
	t.Parallel()

	// Writers without a presence probe default to present=true.
	rtDefault := Runtime{CanonicalWriter: &recordingCanonicalWriter{}}
	present, err := rtDefault.HasLiveRepository(context.Background(), "repo-1")
	if err != nil || !present {
		t.Fatalf("HasLiveRepository(no probe) = (%v, %v), want (true, nil)", present, err)
	}

	// Writers implementing HasLiveRepository return their live answer.
	rtProbe := Runtime{CanonicalWriter: &probeCanonicalWriter{present: false}}
	present, err = rtProbe.HasLiveRepository(context.Background(), "repo-1")
	if err != nil || present {
		t.Fatalf("HasLiveRepository(probe false) = (%v, %v), want (false, nil)", present, err)
	}
}
