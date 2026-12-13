// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossrepo

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// replacingWriter records the same-generation replace call (#12724) and
// returns a configured result, alongside the persister and wake ports.
type replacingWriter struct {
	orderedWakeRecorder
	replaces []RepoDependencyGenerationReplace
	result   RepoDependencyGenerationReplaceResult
	err      error
}

func (w *replacingWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req RepoDependencyGenerationReplace,
) (RepoDependencyGenerationReplaceResult, error) {
	w.events = append(w.events, "replace_intents")
	w.replaces = append(w.replaces, req)
	if w.err != nil {
		return w.result, w.err
	}
	resolved, err := persistReplaceResolution(ctx, &w.orderedWakeRecorder, req)
	if err != nil {
		return RepoDependencyGenerationReplaceResult{}, err
	}
	result := w.result
	result.Resolved = resolved
	return result, nil
}

func retractionCounter(t *testing.T, reader *sdkmetric.ManualReader, kind string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_relationship_generation_retractions_total" {
				continue
			}
			sum, _ := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionKind)); ok && v.AsString() == kind {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func newReplaceTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

// TestCrossRepoResolutionReplacesGenerationIntentsAuthoritatively pins the
// #12724 seam: a resolution hands the writer its whole intent set and kept
// resolved and candidate rows for one atomic same-generation replace, and the
// pruned targets the writer reports are woken after activation.
func TestCrossRepoResolutionReplacesGenerationIntentsAuthoritatively(t *testing.T) {
	t.Parallel()

	instruments, reader := newReplaceTestInstruments(t)
	writer := &replacingWriter{
		orderedWakeRecorder: orderedWakeRecorder{upsertResult: ResolvedUpsertResult{RepoIDs: []string{"repo-a", "repo-b"}}},
		result: RepoDependencyGenerationReplaceResult{
			PrunedIntents: 1, PrunedResolved: 1, PrunedCandidates: 2,
			ReopenedRetractUnits: []string{"repo-a"}, PrunedRepoIDs: []string{"repo-gone"},
		},
	}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: []relationships.EvidenceFact{{
			EvidenceKind: relationships.EvidenceKindTerraformConfigPath, RelationshipType: relationships.RelDeploysFrom,
			SourceRepoID: "repo-a", TargetRepoID: "repo-b", Confidence: 0.95,
		}}},
		IntentWriter: writer, Persister: writer, CorrelationWake: writer, Instruments: instruments,
	}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repo-a", "gen-2"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(writer.replaces) != 1 {
		t.Fatalf("replace calls = %d, want 1", len(writer.replaces))
	}
	req := writer.replaces[0]
	if req.ScopeID != "git-repository-scope:repo-a" || req.GenerationID != "gen-2" ||
		req.SourceRunID != crossRepoContributionSourceRunID("git-repository-scope:repo-a") {
		t.Fatalf("replace identity = %+v", req)
	}
	if len(req.Rows) != 1 || len(req.Resolved) != 1 || req.Resolved[0].TargetRepoID != "repo-b" {
		t.Fatalf("replace rows=%d resolved=%#v, want the one write intent and its resolved edge", len(req.Rows), req.Resolved)
	}
	retract := req.RetractRow("repo-a")
	if retract.PartitionKey != "retract:repo:repo-a" || retract.GenerationID != "gen-2" ||
		retract.Payload["action"] != "retract" {
		t.Fatalf("retract row = %+v, want the generation's retract:repo:repo-a row", retract)
	}
	assertEventBefore(t, writer.events, "replace_intents", "activate")
	got := append([]string(nil), writer.wakeCalls[0]...)
	slices.Sort(got)
	if want := []string{"repo-a", "repo-b", "repo-gone"}; !slices.Equal(got, want) {
		t.Fatalf("woken repos = %v, want %v", got, want)
	}
	for kind, want := range map[string]int64{
		"intents_pruned": 1, "resolved_pruned": 1, "candidates_pruned": 2, "retract_reopened": 1,
	} {
		if n := retractionCounter(t, reader, kind); n != want {
			t.Errorf("%s = %d, want %d", kind, n, want)
		}
	}
}

// TestCrossRepoResolutionEmptyEvidenceReplacesGeneration pins that the
// empty-evidence path also replaces: every resolved row of the generation is
// pruned (no kept set) and the pruned target is woken.
func TestCrossRepoResolutionEmptyEvidenceReplacesGeneration(t *testing.T) {
	t.Parallel()

	writer := &replacingWriter{result: RepoDependencyGenerationReplaceResult{PrunedRepoIDs: []string{"repository:r_owner"}}}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{},
		IntentWriter:   writer, Persister: writer, CorrelationWake: writer,
	}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repository:r_reader", "gen-1"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if len(writer.replaces) != 1 || len(writer.replaces[0].Resolved) != 0 {
		t.Fatalf("replaces = %#v, want one with an empty kept resolved set", writer.replaces)
	}
	if req := writer.replaces[0]; len(req.Rows) != 0 || len(req.RetractRows) != 1 || req.RetractRows[0].Payload["action"] != "retract" {
		t.Fatalf("rows = %#v retract rows = %#v, want only the reader's retract row", req.Rows, req.RetractRows)
	}
	if len(writer.wakeCalls) != 1 || !slices.Contains(writer.wakeCalls[0], "repository:r_owner") {
		t.Fatalf("wake calls = %v, want the pruned owner woken", writer.wakeCalls)
	}
}

// TestCrossRepoResolutionReplaceFailureFencesActivation pins that a failed
// replace fails the resolution before activation.
func TestCrossRepoResolutionReplaceFailureFencesActivation(t *testing.T) {
	t.Parallel()

	replaceErr := errors.New("replace failed")
	writer := &replacingWriter{err: replaceErr}
	handler := CrossRepoRelationshipHandler{
		EvidenceLoader: &fakeEvidenceFactLoader{facts: []relationships.EvidenceFact{{
			EvidenceKind: relationships.EvidenceKindTerraformConfigPath, RelationshipType: relationships.RelDeploysFrom,
			SourceRepoID: "repo-a", TargetRepoID: "repo-b", Confidence: 0.95,
		}}},
		IntentWriter: writer, Persister: writer,
	}
	if _, err := handler.Resolve(context.Background(), "git-repository-scope:repo-a", "gen-2"); !errors.Is(err, replaceErr) {
		t.Fatalf("Resolve() error = %v, want the replace error", err)
	}
	if slices.Contains(writer.events, "activate") {
		t.Fatalf("events = %v, want no activation after a failed replace", writer.events)
	}
}
