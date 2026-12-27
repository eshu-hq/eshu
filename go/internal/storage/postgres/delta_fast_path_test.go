// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func pendingDeltaLoadWork(generationID string) projector.ScopeGenerationWork {
	work := deltaUnionLoadWork(generationID)
	work.Generation.Status = scope.GenerationStatusPending
	work.Generation.IsDelta = true
	return work
}

func activeDeltaLoadWork(generationID string) projector.ScopeGenerationWork {
	work := deltaUnionLoadWork(generationID)
	work.Generation.Status = scope.GenerationStatusActive
	work.Generation.IsDelta = true
	return work
}

func deltaUnionMetricCount(t *testing.T, reader *sdkmetric.ManualReader, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_projector_delta_union_total" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value(telemetry.MetricDimensionOutcome); ok && v.AsString() == outcome {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func deltaUnionFactsHistogramKinds(t *testing.T, reader *sdkmetric.ManualReader, outcome string) map[string]uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	counts := map[string]uint64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_projector_delta_union_facts" {
				continue
			}
			hist := m.Data.(metricdata.Histogram[int64])
			for _, dp := range hist.DataPoints {
				outAttr, ok1 := dp.Attributes.Value(telemetry.MetricDimensionOutcome)
				kindAttr, ok2 := dp.Attributes.Value(telemetry.MetricDimensionKind)
				if ok1 && ok2 && outAttr.AsString() == outcome {
					counts[kindAttr.AsString()] += dp.Count
				}
			}
		}
	}
	return counts
}

func TestFactStoreLoadProjectionFactsPendingFastPathSkipsBaseRead(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{}, // delta page statement_timeout
			{rows: deltaUnionDeltaRows()},
			{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
			{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			{rows: [][]any{{"gen-base-1"}}}, // prior-chain facts existence probe (0 payload rows)
		},
	}

	loaded, err := NewFactStore(db).WithInstruments(instruments).LoadProjectionFacts(
		context.Background(),
		pendingDeltaLoadWork("gen-delta-1"),
	)
	if err != nil {
		t.Fatalf("LoadProjectionFacts(fast path) error = %v, want nil", err)
	}
	if !loaded.FastPath || loaded.UnionOutcome != projector.DeltaUnionFastPath || loaded.UnionBaseGenerationID != "" {
		t.Fatalf("fast-path result = (FastPath=%v, Outcome=%q, Base=%q), want (true, %q, empty)",
			loaded.FastPath, loaded.UnionOutcome, loaded.UnionBaseGenerationID, projector.DeltaUnionFastPath)
	}
	if loaded.ProjectionMode != telemetry.DeltaProjectionModeFastPath {
		t.Fatalf("ProjectionMode = %q, want %q", loaded.ProjectionMode, telemetry.DeltaProjectionModeFastPath)
	}
	if got, want := len(loaded.Facts), 2; got != want {
		t.Fatalf("loaded facts = %d, want %d (delta only, zero base rows)", got, want)
	}
	if got, want := len(db.queries), 5; got != want {
		t.Fatalf("query count = %d, want %d (existence probe only, no base fact_records page read)", got, want)
	}
	if got := deltaUnionMetricCount(t, reader, string(projector.DeltaUnionFastPath)); got != 1 {
		t.Fatalf("eshu_dp_projector_delta_union_total{outcome=fast_path} = %d, want 1", got)
	}
	kinds := deltaUnionFactsHistogramKinds(t, reader, string(projector.DeltaUnionFastPath))
	if kinds["delta"] != 1 || kinds["base"] != 0 {
		t.Fatalf("fast_path histogram kinds = %v, want delta=1 base=0", kinds)
	}
}

func TestFactStoreLoadProjectionFactsPendingFastPathFailsClosedOnDrainedBaseFacts(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{}, // delta page statement_timeout
			{rows: deltaUnionDeltaRows()},
			{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
			{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			{rows: nil}, // gen-base-1 facts drained from fact_records
		},
	}
	_, err := NewFactStore(db).LoadProjectionFacts(context.Background(), pendingDeltaLoadWork("gen-delta-1"))
	var baseMissing *projector.DeltaBaseMissingError
	if !errors.As(err, &baseMissing) {
		t.Fatalf("LoadProjectionFacts(drained base) err = %v, want *projector.DeltaBaseMissingError", err)
	}
}

func TestFactStoreLoadProjectionFactsPendingCrossFileFallbackLoadsUnion(t *testing.T) {
	t.Parallel()

	helmDeltaRows := [][]any{
		deltaUnionFactRow("delta-repo", "gen-delta-1", "repository", "repository:repo-1",
			`{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_relative_paths":["charts/app/values.yaml"],"delta_deleted_relative_paths":[]}`),
		deltaUnionFactRow("delta-values", "gen-delta-1", "file", "file:repo-1:charts/app/values.yaml",
			`{"repo_id":"repo-1","relative_path":"charts/app/values.yaml"}`),
	}
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{},
			{rows: helmDeltaRows},
			{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
			{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			{},
			{rows: deltaUnionBaseRows()},
		},
	}

	loaded, err := NewFactStore(db).LoadProjectionFacts(context.Background(), pendingDeltaLoadWork("gen-delta-1"))
	if err != nil {
		t.Fatalf("LoadProjectionFacts(helm fallback) error = %v, want nil", err)
	}
	if loaded.FastPath || loaded.UnionOutcome != projector.DeltaUnionCrossFileFallback || loaded.UnionBaseGenerationID != "gen-base-1" {
		t.Fatalf("cross-file fallback = (FastPath=%v, Outcome=%q, Base=%q), want (false, %q, gen-base-1)",
			loaded.FastPath, loaded.UnionOutcome, loaded.UnionBaseGenerationID, projector.DeltaUnionCrossFileFallback)
	}
	if loaded.ProjectionMode != telemetry.DeltaProjectionModeUnionCrossFileFallback {
		t.Fatalf("ProjectionMode = %q, want %q", loaded.ProjectionMode, telemetry.DeltaProjectionModeUnionCrossFileFallback)
	}
}

func TestFactStoreLoadProjectionFactsActiveRebuildLoadsUnion(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{},
			{rows: deltaUnionDeltaRows()},
			{rows: [][]any{{true, "commit-base", "commit-base", false, "active", "gen-delta-1"}}},
			{rows: [][]any{{"scope-1", "gen-base-1", "superseded"}}},
			{rows: nil}, // retention probe: base intact
			{},
			{rows: deltaUnionBaseRows()},
		},
	}

	loaded, err := NewFactStore(db).LoadProjectionFacts(context.Background(), activeDeltaLoadWork("gen-delta-1"))
	if err != nil {
		t.Fatalf("LoadProjectionFacts(active rebuild) error = %v, want nil", err)
	}
	if loaded.FastPath || loaded.UnionOutcome != projector.DeltaUnionRebuild || loaded.UnionBaseGenerationID != "gen-base-1" {
		t.Fatalf("active rebuild = (FastPath=%v, Outcome=%q, Base=%q), want (false, %q, gen-base-1)",
			loaded.FastPath, loaded.UnionOutcome, loaded.UnionBaseGenerationID, projector.DeltaUnionRebuild)
	}
	if loaded.ProjectionMode != telemetry.DeltaProjectionModeUnionRebuild {
		t.Fatalf("ProjectionMode = %q, want %q", loaded.ProjectionMode, telemetry.DeltaProjectionModeUnionRebuild)
	}
}

func TestFactStoreLoadProjectionFactsPendingFastPathFailsClosedOnMissingBaseAndScopeMismatch(t *testing.T) {
	t.Parallel()

	t.Run("missing base refuses closed without reading base facts", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{},
				{rows: deltaUnionDeltaRows()},
				{rows: [][]any{{true, "commit-missing", "commit-missing", false, "pending", "gen-active-old"}}},
				{rows: nil},
			},
		}
		_, err := NewFactStore(db).LoadProjectionFacts(context.Background(), pendingDeltaLoadWork("gen-delta-1"))
		var missing *projector.DeltaBaseMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("LoadProjectionFacts(missing base) error = %v, want DeltaBaseMissingError", err)
		}
	})

	t.Run("missing delta_generation flag reports scope mismatch and refuses projection", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{},
				{rows: deltaUnionNonDeltaScopeRows()},
				{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
				{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			},
		}
		loaded, err := NewFactStore(db).LoadProjectionFacts(context.Background(), pendingDeltaLoadWork("gen-delta-1"))
		if err != nil {
			t.Fatalf("LoadProjectionFacts(scope mismatch) error = %v, want nil load with mismatch outcome", err)
		}
		if loaded.FastPath || loaded.UnionOutcome != projector.DeltaUnionScopeMismatch {
			t.Fatalf("scope mismatch = (FastPath=%v, Outcome=%q), want (false, %q)",
				loaded.FastPath, loaded.UnionOutcome, projector.DeltaUnionScopeMismatch)
		}
		if _, err := loaded.ProjectionGeneration(pendingDeltaLoadWork("gen-delta-1").Generation); err == nil {
			t.Fatal("ProjectionGeneration(scope mismatch) error = nil, want refusal")
		}
	})
}

func TestFactStoreCountFactsPendingVsActiveDelta(t *testing.T) {
	t.Parallel()

	t.Run("pending delta with active prior generation counts only delta rows", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
				{rows: [][]any{{5}}},
			},
		}
		got, err := NewFactStore(db).CountFacts(context.Background(), "scope-1", "gen-delta-1")
		if err != nil {
			t.Fatalf("CountFacts(pending delta) error = %v, want nil", err)
		}
		if got != 5 {
			t.Fatalf("CountFacts(pending delta) = %d, want 5 (delta only)", got)
		}
		if len(db.queries) != 2 {
			t.Fatalf("query count = %d, want 2 (target + delta count only)", len(db.queries))
		}
	})

	t.Run("active incremental delta sums entire chain", func(t *testing.T) {
		t.Parallel()
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{{true, "commit-d1", "commit-f", true, "active", "gen-d2"}}},
				{rows: [][]any{
					{"gen-f", false, "superseded", "commit-f"},
					{"gen-d1", true, "superseded", "commit-d1"},
					{"gen-d2", true, "active", "commit-d2"},
				}},
				{rows: nil}, // retention probe: F and D1 intact
				{rows: [][]any{{1000}}},
				{rows: [][]any{{12}}},
				{rows: [][]any{{4}}},
			},
		}
		got, err := NewFactStore(db).CountFacts(context.Background(), "scope-1", "gen-d2")
		if err != nil {
			t.Fatalf("CountFacts(active chain) error = %v, want nil", err)
		}
		if got != 1016 {
			t.Fatalf("CountFacts(active chain) = %d, want 1016 (F + D1 + D2)", got)
		}
	})
}

func TestFactStoreListFactsAlwaysLoadsFullUnionForPendingDelta(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{},
			{rows: deltaUnionDeltaRows()},
			{rows: [][]any{{true, "commit-base", "commit-base", false, "pending", "gen-base-1"}}},
			{rows: [][]any{{"scope-1", "gen-base-1", "active"}}},
			{},
			{rows: deltaUnionBaseRows()},
		},
	}
	loaded, err := NewFactStore(db).ListFacts(context.Background(), "scope-1", "gen-delta-1")
	if err != nil {
		t.Fatalf("ListFacts(pending delta) error = %v, want nil", err)
	}
	if len(loaded) != 3 {
		t.Fatalf("ListFacts(pending delta) len = %d, want 3 (full union including base-other)", len(loaded))
	}
}

// TestFactStoreLoadProjectionFactsPendingPredecessorMismatchFallsBackToRebuild
// proves M-5: a pending delta whose resolved chain predecessor does not match
// the scope's active_generation_id (e.g., an unfenced delta racing an
// interleaved full snapshot) must not take the O(changed) fast path and must
// fall back to chain union (DeltaUnionRebuild) instead of mixing trees.
func TestFactStoreLoadProjectionFactsPendingPredecessorMismatchFallsBackToRebuild(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{}, // delta page statement_timeout
			{rows: deltaUnionDeltaRows()},
			{rows: [][]any{{true, "", "", true, "pending", "gen-full-interleaved"}}},
			{rows: [][]any{
				{"gen-f1", false, "superseded", ""},
				{"gen-delta-1", true, "pending", ""},
			}},
			{rows: nil}, // retention probe: gen-f1 intact
			{},          // base page statement_timeout
			{rows: deltaUnionBaseRows()},
		},
	}

	loaded, err := NewFactStore(db).LoadProjectionFacts(context.Background(), pendingDeltaLoadWork("gen-delta-1"))
	if err != nil {
		t.Fatalf("LoadProjectionFacts(predecessor mismatch) error = %v, want nil", err)
	}
	if loaded.FastPath {
		t.Fatalf("LoadProjectionFacts(predecessor mismatch) FastPath = true, want false fallback to rebuild")
	}
	if loaded.UnionOutcome != projector.DeltaUnionRebuild || loaded.ProjectionMode != telemetry.DeltaProjectionModeUnionRebuild {
		t.Fatalf("LoadProjectionFacts(predecessor mismatch) = (Outcome=%q, Mode=%q), want (%q, %q)",
			loaded.UnionOutcome, loaded.ProjectionMode, projector.DeltaUnionRebuild, telemetry.DeltaProjectionModeUnionRebuild)
	}
	if loaded.UnionBaseGenerationID != "gen-f1" {
		t.Fatalf("UnionBaseGenerationID = %q, want gen-f1", loaded.UnionBaseGenerationID)
	}
}

// TestMarkScopeGenerationDeltaIncrementalReturnsErrorOnZeroRowsAffected proves
// M-11: zero rows affected must return an error so silent unstamping cannot
// happen.
func TestMarkScopeGenerationDeltaIncrementalReturnsErrorOnZeroRowsAffected(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 0}}}
	err := markScopeGenerationDeltaIncremental(context.Background(), db, "scope-1", "gen-missing")
	if err == nil {
		t.Fatal("markScopeGenerationDeltaIncremental(0 rows) error = nil, want non-nil error")
	}

	okDB := &fakeExecQueryer{execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 1}}}
	if err := markScopeGenerationDeltaIncremental(context.Background(), okDB, "scope-1", "gen-1"); err != nil {
		t.Fatalf("markScopeGenerationDeltaIncremental(1 row) error = %v, want nil", err)
	}
}
