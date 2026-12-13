// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"slices"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type orderedWakeRecorder struct {
	events       []string
	upsertResult ResolvedUpsertResult
	priorRepos   []string
	priorErr     error
	wakeCalls    [][]string
	wakeResult   CompletionWakeResult
	wakeErr      error
}

func (r *orderedWakeRecorder) UpsertCandidates(_ context.Context, _ string, _ []relationships.Candidate) error {
	r.events = append(r.events, "upsert_candidates")
	return nil
}

func (r *orderedWakeRecorder) UpsertResolved(
	_ context.Context,
	_ string,
	_ []relationships.ResolvedRelationship,
) (ResolvedUpsertResult, error) {
	r.events = append(r.events, "upsert_resolved")
	return r.upsertResult, nil
}

func (r *orderedWakeRecorder) ActivateResolutionGeneration(_ context.Context, _, _ string) error {
	r.events = append(r.events, "activate")
	return nil
}

func (r *orderedWakeRecorder) UpsertIntents(_ context.Context, _ []sharedintent.Row) error {
	r.events = append(r.events, "upsert_intents")
	return nil
}

func (r *orderedWakeRecorder) ListPriorActiveResolvedReposForScope(
	_ context.Context,
	_ string,
	_ string,
) ([]string, error) {
	if r.priorErr != nil {
		return nil, r.priorErr
	}
	return append([]string(nil), r.priorRepos...), nil
}

func (r *orderedWakeRecorder) ReopenDeployableUnitCorrelationsForRepos(
	_ context.Context,
	repoIDs []string,
) (CompletionWakeResult, error) {
	r.events = append(r.events, "wake")
	r.wakeCalls = append(r.wakeCalls, append([]string(nil), repoIDs...))
	if r.wakeErr != nil {
		return CompletionWakeResult{}, r.wakeErr
	}
	return r.wakeResult, nil
}

func assertEventBefore(t *testing.T, events []string, first, second string) {
	t.Helper()
	i := slices.Index(events, first)
	j := slices.Index(events, second)
	if i < 0 || j < 0 || i >= j {
		t.Fatalf("event order %v must contain %q strictly before %q", events, first, second)
	}
}

func hasIncrementalTriggerHistogramCount(
	resources metricdata.ResourceMetrics,
	triggerKind string,
	outcome string,
	wantCount uint64,
) bool {
	for _, scopeMetrics := range resources.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != "eshu_dp_relationship_incremental_trigger_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, dp := range hist.DataPoints {
				var gotKind, gotOutcome string
				for _, kv := range dp.Attributes.ToSlice() {
					switch string(kv.Key) {
					case telemetry.MetricDimensionTriggerKind:
						gotKind = kv.Value.AsString()
					case telemetry.MetricDimensionOutcome:
						gotOutcome = kv.Value.AsString()
					}
				}
				if gotKind == triggerKind && gotOutcome == outcome && dp.Count == wantCount {
					return true
				}
			}
		}
	}
	return false
}

func TestCrossRepoResolutionWakesAfterActivationAndCoversRetractedRepos(t *testing.T) {
	t.Parallel()

	t.Run("non_empty_wake_runs_after_activation_with_prior_repos", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		instruments, err := telemetry.NewInstruments(provider.Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments() error = %v", err)
		}

		recorder := &orderedWakeRecorder{
			upsertResult: ResolvedUpsertResult{Inserted: 1, RepoIDs: []string{"repo-a", "repo-b"}},
			priorRepos:   []string{"repo-a", "repo-c"},
			wakeResult:   CompletionWakeResult{Reopened: 1},
		}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader: &fakeEvidenceFactLoader{
				facts: []relationships.EvidenceFact{
					{
						EvidenceKind:     relationships.EvidenceKindTerraformConfigPath,
						RelationshipType: relationships.RelDeploysFrom,
						SourceRepoID:     "repo-a",
						TargetRepoID:     "repo-b",
						Confidence:       0.95,
					},
				},
			},
			IntentWriter:    recorder,
			Persister:       recorder,
			CorrelationWake: recorder,
			Instruments:     instruments,
		}

		if _, err := handler.Resolve(context.Background(), "git-repository-scope:repo-a", "gen-2"); err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		assertEventBefore(t, recorder.events, "activate", "wake")
		if len(recorder.wakeCalls) != 1 {
			t.Fatalf("wake call count = %d, want 1", len(recorder.wakeCalls))
		}
		gotRepos := append([]string(nil), recorder.wakeCalls[0]...)
		slices.Sort(gotRepos)
		wantRepos := []string{"repo-a", "repo-b", "repo-c"}
		if !slices.Equal(gotRepos, wantRepos) {
			t.Fatalf("woken repos = %v, want %v", gotRepos, wantRepos)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		if !hasIncrementalTriggerHistogramCount(rm, telemetry.RelationshipIncrementalTriggerKindCompletionWake, telemetry.RelationshipMaintenanceOutcomeSuccess, 1) {
			t.Fatal("missing completion_wake incremental trigger duration point")
		}
	})

	t.Run("empty_evidence_retraction_wakes_prior_repos_after_activation", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		instruments, err := telemetry.NewInstruments(provider.Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments() error = %v", err)
		}

		recorder := &orderedWakeRecorder{
			priorRepos: []string{"repository:r_deploy", "repository:r_service"},
			wakeResult: CompletionWakeResult{Reopened: 1},
		}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader:  &fakeEvidenceFactLoader{facts: nil},
			IntentWriter:    recorder,
			Persister:       recorder,
			CorrelationWake: recorder,
			Instruments:     instruments,
		}

		if _, err := handler.Resolve(context.Background(), "git-repository-scope:repository:r_deploy", "gen-empty"); err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		assertEventBefore(t, recorder.events, "activate", "wake")
		if len(recorder.wakeCalls) != 1 {
			t.Fatalf("wake call count = %d, want 1", len(recorder.wakeCalls))
		}
		gotRepos := append([]string(nil), recorder.wakeCalls[0]...)
		slices.Sort(gotRepos)
		wantRepos := []string{"repository:r_deploy", "repository:r_service"}
		if !slices.Equal(gotRepos, wantRepos) {
			t.Fatalf("woken repos = %v, want %v", gotRepos, wantRepos)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		if !hasIncrementalTriggerHistogramCount(rm, telemetry.RelationshipIncrementalTriggerKindCompletionWake, telemetry.RelationshipMaintenanceOutcomeSuccess, 1) {
			t.Fatal("missing completion_wake incremental trigger duration point on retraction")
		}
	})

	t.Run("non_empty_evidence_below_threshold_retraction_wakes_prior_repos_after_activation", func(t *testing.T) {
		t.Parallel()
		recorder := &orderedWakeRecorder{
			priorRepos: []string{"repository:r_deploy", "repository:r_config"},
			wakeResult: CompletionWakeResult{Reopened: 1},
		}
		handler := CrossRepoRelationshipHandler{
			EvidenceLoader: &fakeEvidenceFactLoader{
				facts: []relationships.EvidenceFact{
					{
						EvidenceKind:     relationships.EvidenceKindTerraformConfigPath,
						RelationshipType: relationships.RelDiscoversConfigIn,
						SourceRepoID:     "repository:r_deploy",
						TargetRepoID:     "repository:r_config",
						Confidence:       0.50,
						Rationale:        "below admission threshold",
					},
				},
			},
			IntentWriter:    recorder,
			Persister:       recorder,
			CorrelationWake: recorder,
		}

		if _, err := handler.Resolve(context.Background(), "git-repository-scope:repository:r_deploy", "gen-low"); err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
		assertEventBefore(t, recorder.events, "activate", "wake")
		if len(recorder.wakeCalls) != 1 {
			t.Fatalf("wake call count = %d, want 1", len(recorder.wakeCalls))
		}
		gotRepos := append([]string(nil), recorder.wakeCalls[0]...)
		slices.Sort(gotRepos)
		wantRepos := []string{"repository:r_config", "repository:r_deploy"}
		if !slices.Equal(gotRepos, wantRepos) {
			t.Fatalf("woken repos = %v, want %v", gotRepos, wantRepos)
		}
	})
}

// ReplaceRepoDependencyGenerationIntents persists the replace's candidates
// and resolved rows through the recorder's own persister methods, as the
// production writer does inside its transaction, and forwards its rows to
// UpsertIntents; this double does not model same-generation pruning.
func (r *orderedWakeRecorder) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req RepoDependencyGenerationReplace,
) (RepoDependencyGenerationReplaceResult, error) {
	resolved, err := persistReplaceResolution(ctx, r, req)
	if err != nil {
		return RepoDependencyGenerationReplaceResult{}, err
	}
	result := RepoDependencyGenerationReplaceResult{Resolved: resolved}
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return result, nil
	}
	return result, r.UpsertIntents(ctx, rows)
}
