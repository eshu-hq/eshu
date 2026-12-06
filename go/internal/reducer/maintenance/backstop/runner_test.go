// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeLeaseStore struct {
	mu           sync.Mutex
	held         map[int]bool
	contendShard map[int]bool
	claimCalls   int
	releaseCalls int
	claimErr     error
	released     []int
	releaseNoCtx bool
}

func (s *fakeLeaseStore) ClaimPartitionLease(
	_ context.Context,
	domain string,
	partitionID, _ int,
	_ string,
	_ time.Duration,
) (bool, error) {
	if domain != LeaseDomain {
		return false, errors.New("unexpected lease domain: " + domain)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimCalls++
	if s.claimErr != nil {
		return false, s.claimErr
	}
	if s.contendShard[partitionID] {
		return false, nil
	}
	if s.held == nil {
		s.held = make(map[int]bool)
	}
	s.held[partitionID] = true
	return true, nil
}

func (s *fakeLeaseStore) ReleasePartitionLease(
	ctx context.Context,
	domain string,
	partitionID, _ int,
	_ string,
) error {
	if domain != LeaseDomain {
		return errors.New("unexpected lease domain: " + domain)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseCalls++
	s.releaseNoCtx = ctx.Err() == nil
	delete(s.held, partitionID)
	s.released = append(s.released, partitionID)
	return nil
}

type fakeBackstopStore struct {
	mu            sync.Mutex
	corpusState   CorpusState
	windows       map[int]func(cursor string, limit int) WindowSnapshot
	loadCalls     []string
	repairCalls   []repairCall
	repairResult  RepairResult
	repairErr     error
	loadErr       error
	onRepairStart func(ctx context.Context)
}

type repairCall struct {
	drifted   []Partition
	allWindow []Partition
}

func (s *fakeBackstopStore) LoadCorpusState(context.Context) (CorpusState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.corpusState, nil
}

func (s *fakeBackstopStore) LoadShardWindow(
	_ context.Context,
	shardID, _ int,
	cursor string,
	limit int,
) (WindowSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return WindowSnapshot{}, s.loadErr
	}
	s.loadCalls = append(s.loadCalls, cursor)
	if fn := s.windows[shardID]; fn != nil {
		return fn(cursor, limit), nil
	}
	return WindowSnapshot{}, nil
}

func (s *fakeBackstopStore) RepairPartitions(
	ctx context.Context,
	_ CorpusState,
	relationshipDrifted []Partition,
	allWindow []Partition,
) (RepairResult, error) {
	if s.onRepairStart != nil {
		s.onRepairStart(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairCalls = append(s.repairCalls, repairCall{
		drifted:   append([]Partition(nil), relationshipDrifted...),
		allWindow: append([]Partition(nil), allWindow...),
	})
	if s.repairErr != nil {
		return RepairResult{}, s.repairErr
	}
	return s.repairResult, nil
}

func newBackstopTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("backstop-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func metricSumInt64(t *testing.T, reader *sdkmetric.ManualReader, name string, wantAttrs map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if attrsMatch(dp.Attributes, wantAttrs) {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func metricHistogramCount(t *testing.T, reader *sdkmetric.ManualReader, name string, wantAttrs map[string]string) uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, dp := range hist.DataPoints {
				if attrsMatch(dp.Attributes, wantAttrs) {
					total += dp.Count
				}
			}
		}
	}
	return total
}

func attrsMatch(set attribute.Set, want map[string]string) bool {
	matched := 0
	for _, kv := range set.ToSlice() {
		if w, ok := want[string(kv.Key)]; ok {
			if kv.Value.AsString() != w {
				return false
			}
			matched++
		}
	}
	return matched == len(want)
}

func ptrTime(t time.Time) *time.Time { return &t }
func ptrStr(s string) *string        { return &s }

func TestDetectPartitionDrift(t *testing.T) {
	t.Parallel()

	committed := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	olderActivity := committed.Add(-time.Minute)
	newerActivity := committed.Add(time.Minute)
	p := Partition{ScopeID: "scope-1", GenerationID: "gen-1"}

	cases := []struct {
		name      string
		candidate DriftCandidate
		activity  *time.Time
		want      string
		drifted   bool
	}{
		{
			name:      "missing phase",
			candidate: DriftCandidate{Partition: p},
			want:      telemetry.RelationshipBackstopDriftReasonMissingPhase,
			drifted:   true,
		},
		{
			name:      "reopen owed",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ReopenOwed: true, ArgoCDIndexed: true, MemoFingerprint: ptrStr("fp-cur")},
			want:      telemetry.RelationshipBackstopDriftReasonReopenOwed,
			drifted:   true,
		},
		{
			name:      "argocd unindexed",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: false, MemoFingerprint: ptrStr("fp-cur")},
			want:      telemetry.RelationshipBackstopDriftReasonArgoCDStale,
			drifted:   true,
		},
		{
			name:      "argocd stale vs corpus activity",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: true},
			activity:  ptrTime(newerActivity),
			want:      telemetry.RelationshipBackstopDriftReasonArgoCDStale,
			drifted:   true,
		},
		{
			name:      "argocd fresh steady state",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: true},
			activity:  ptrTime(olderActivity),
			drifted:   false,
		},
		{
			name:      "memo missing",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: false},
			want:      telemetry.RelationshipBackstopDriftReasonMemoStale,
			drifted:   true,
		},
		{
			name:      "memo stale",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: false, MemoFingerprint: ptrStr("fp-old")},
			want:      telemetry.RelationshipBackstopDriftReasonMemoStale,
			drifted:   true,
		},
		{
			name:      "non-argocd steady state",
			candidate: DriftCandidate{Partition: p, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: false, MemoFingerprint: ptrStr("fp-cur")},
			activity:  ptrTime(newerActivity),
			drifted:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := DetectPartitionDrift(tc.candidate, "fp-cur", tc.activity)
			if ok != tc.drifted || got != tc.want {
				t.Fatalf("DetectPartitionDrift() = (%q, %t), want (%q, %t)", got, ok, tc.want, tc.drifted)
			}
		})
	}
}

func TestRunnerSteadyStateZeroDriftReleasesLeasesAndRecordsMetrics(t *testing.T) {
	t.Parallel()

	committed := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	olderActivity := committed.Add(-time.Minute)
	inst, reader := newBackstopTestInstruments(t)
	leases := &fakeLeaseStore{contendShard: map[int]bool{1: true}}
	store := &fakeBackstopStore{
		corpusState: CorpusState{
			CurrentCatalogFP:       "fp-cur",
			LatestCorpusActivityAt: ptrTime(olderActivity),
		},
		windows: map[int]func(string, int) WindowSnapshot{
			0: func(string, int) WindowSnapshot {
				return WindowSnapshot{
					Partitions: []DriftCandidate{
						{
							Partition:        Partition{ScopeID: "scope-0", GenerationID: "gen-0"},
							PhaseCommittedAt: ptrTime(committed),
							ArgoCDIndexed:    true,
							MemoFingerprint:  ptrStr("fp-cur"),
						},
					},
				}
			},
		},
	}

	runner := &Runner{
		Store:       store,
		LeaseStore:  leases,
		Config:      Config{Owner: "r1", ShardCount: 2, WindowLimit: 64, Workers: 2, LeaseTTL: time.Minute},
		Instruments: inst,
	}
	if err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if len(leases.held) != 0 {
		t.Fatalf("leases still held after idle tick: %v", leases.held)
	}
	if len(store.repairCalls) != 1 || len(store.repairCalls[0].drifted) != 0 || len(store.repairCalls[0].allWindow) != 1 {
		t.Fatalf("repairCalls = %+v, want 1 steady-state call with 0 drifted and 1 window partition", store.repairCalls)
	}
	if got := metricHistogramCount(t, reader, "eshu_dp_relationship_incremental_trigger_duration_seconds", map[string]string{
		telemetry.MetricDimensionTriggerKind: telemetry.RelationshipIncrementalTriggerKindBackstop,
		telemetry.MetricDimensionOutcome:     telemetry.RelationshipMaintenanceOutcomeSkipped,
	}); got != 1 {
		t.Fatalf("skipped trigger duration count = %d, want 1", got)
	}
	if got := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
		telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeContended,
	}); got != 1 {
		t.Fatalf("contended shard metric count = %d, want 1", got)
	}
	if got := metricHistogramCount(t, reader, "eshu_dp_relationship_backstop_shard_duration_seconds", map[string]string{
		telemetry.MetricDimensionOutcome: telemetry.RelationshipMaintenanceOutcomeSuccess,
	}); got != 1 {
		t.Fatalf("success shard metric count = %d, want 1", got)
	}
}

func TestRunnerDriftCursorPaginationWrapAndCancelRelease(t *testing.T) {
	t.Parallel()

	committed := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	newerActivity := committed.Add(time.Minute)
	inst, reader := newBackstopTestInstruments(t)
	leases := &fakeLeaseStore{}
	store := &fakeBackstopStore{
		corpusState: CorpusState{
			CurrentCatalogFP:       "fp-cur",
			LatestCorpusActivityAt: ptrTime(newerActivity),
		},
		repairResult: RepairResult{
			RelationshipPublished: 4,
			ReopenedByDomain:      map[string]int{"deployable_unit_correlation": 2},
		},
		windows: map[int]func(string, int) WindowSnapshot{
			0: func(cursor string, _ int) WindowSnapshot {
				if cursor == "" {
					return WindowSnapshot{
						HasMore: true,
						Partitions: []DriftCandidate{
							{Partition: Partition{ScopeID: "scope-a", GenerationID: "g1"}}, // missing_phase
							{Partition: Partition{ScopeID: "scope-b", GenerationID: "g2"}, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, HasArgoCDManifest: true},
						},
					}
				}
				return WindowSnapshot{
					HasMore: false,
					Partitions: []DriftCandidate{
						{Partition: Partition{ScopeID: "scope-c", GenerationID: "g3"}, PhaseCommittedAt: ptrTime(committed), ArgoCDIndexed: true, MemoFingerprint: ptrStr("fp-old")},
					},
				}
			},
		},
	}

	runner := &Runner{
		Store:       store,
		LeaseStore:  leases,
		Config:      Config{Owner: "r1", ShardCount: 1, WindowLimit: 2, Workers: 1, LeaseTTL: time.Minute},
		Instruments: inst,
	}

	if err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce pass 1 error = %v", err)
	}
	if got := runner.CursorSnapshot()[0]; got != "scope-b" {
		t.Fatalf("cursor after full window = %q, want scope-b", got)
	}
	if err := runner.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce pass 2 error = %v", err)
	}
	if got := runner.CursorSnapshot()[0]; got != "" {
		t.Fatalf("cursor after short final window = %q, want wrapped empty", got)
	}
	wantCursors := []string{"", "scope-b"}
	if !slices.Equal(store.loadCalls, wantCursors) {
		t.Fatalf("load cursors = %v, want %v", store.loadCalls, wantCursors)
	}
	if got := metricSumInt64(t, reader, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		telemetry.MetricDimensionReason: telemetry.RelationshipBackstopDriftReasonMissingPhase,
	}); got != 1 {
		t.Fatalf("missing_phase drift = %d, want 1", got)
	}
	if got := metricSumInt64(t, reader, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		telemetry.MetricDimensionReason: telemetry.RelationshipBackstopDriftReasonArgoCDStale,
	}); got != 1 {
		t.Fatalf("argocd_stale drift = %d, want 1", got)
	}
	if got := metricSumInt64(t, reader, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		telemetry.MetricDimensionReason: telemetry.RelationshipBackstopDriftReasonMemoStale,
	}); got != 1 {
		t.Fatalf("memo_stale drift = %d, want 1", got)
	}
	if got := metricSumInt64(t, reader, "eshu_dp_relationship_backstop_drift_total", map[string]string{
		telemetry.MetricDimensionReason: telemetry.RelationshipBackstopDriftReasonCorrelationChanged,
	}); got != 4 {
		t.Fatalf("correlation_changed drift = %d, want 4", got)
	}

	// Verify canceled context releases lease via context.WithoutCancel without advancing cursor.
	leases.mu.Lock()
	leases.releaseNoCtx = false
	leases.mu.Unlock()
	cancelCtx, cancel := context.WithCancel(context.Background())
	store.onRepairStart = func(context.Context) { cancel() }
	store.repairErr = context.Canceled
	err := runner.RunOnce(cancelCtx)
	if err == nil {
		t.Fatal("RunOnce under cancel error = nil, want canceled error")
	}
	if len(leases.held) != 0 || !leases.releaseNoCtx {
		t.Fatalf("leases after canceled RunOnce: held=%v releaseNoCtx=%t", leases.held, leases.releaseNoCtx)
	}
}
