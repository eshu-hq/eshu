// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fakeProducerActivationStore serves a queue of obligations and scripted
// settle results, recording every call.
type fakeProducerActivationStore struct {
	mu       sync.Mutex
	queue    []Activation
	settles  map[string][]SettleResult
	settleEr map[string][]error
	calls    []string
	pruned   int
	stats    Stats
}

func (f *fakeProducerActivationStore) ClaimProducerActivation(_ context.Context, owner string, _ time.Duration) (*Activation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "claim:"+owner)
	if len(f.queue) == 0 {
		return nil, nil
	}
	work := f.queue[0]
	f.queue = f.queue[1:]
	work.LeaseOwner = owner
	return &work, nil
}

func (f *fakeProducerActivationStore) SettleProducerActivation(_ context.Context, work Activation) (SettleResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "settle:"+work.GenerationID)
	if errs := f.settleEr[work.GenerationID]; len(errs) > 0 {
		err := errs[0]
		f.settleEr[work.GenerationID] = errs[1:]
		if err != nil {
			return SettleResult{}, err
		}
	}
	results := f.settles[work.GenerationID]
	if len(results) == 0 {
		return SettleResult{Outcome: OutcomeNotOwner}, nil
	}
	result := results[0]
	f.settles[work.GenerationID] = results[1:]
	return result, nil
}

func (f *fakeProducerActivationStore) PruneProducerActivations(context.Context, time.Duration, int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pruned, nil
}

func (f *fakeProducerActivationStore) ProducerActivationStats(context.Context) (Stats, error) {
	return f.stats, nil
}

func newProducerActivationRunnerForTest(
	t *testing.T, store *fakeProducerActivationStore,
) (*Runner, *sdkmetric.ManualReader, *bytes.Buffer) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)
	var logs bytes.Buffer
	return &Runner{
		Store:       store,
		Config:      Config{Owner: "consumer-1", MaxPerCycle: 8},
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}, reader, &logs
}

func collectProducerActivationMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	return rm
}

func TestProducerActivationRunnerSettlesOneCycleAndCountsReopenedByDomain(t *testing.T) {
	t.Parallel()
	store := &fakeProducerActivationStore{
		queue: []Activation{{ScopeID: "s", GenerationID: "g1", CreatedAt: time.Now().Add(-time.Minute)}},
		settles: map[string][]SettleResult{
			"g1": {{
				Outcome:  OutcomeCompleted,
				Reopened: map[string]int{"kubernetes_correlation_materialization": 2},
			}},
		},
	}
	runner, reader, logs := newProducerActivationRunnerForTest(t, store)
	processed, err := runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, processed)
	require.Equal(t, []string{"claim:consumer-1", "settle:g1", "claim:consumer-1"}, store.calls)
	rm := collectProducerActivationMetrics(t, reader)
	require.EqualValues(t, 1, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_settle_total", map[string]string{"outcome": "completed"}))
	require.EqualValues(t, 2, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_reopened_total", map[string]string{"domain": "kubernetes_correlation_materialization"}))
	require.EqualValues(t, 1, producerHistogramCount(t, rm, "eshu_dp_relationship_incremental_trigger_duration_seconds", map[string]string{
		telemetry.MetricDimensionTriggerKind: telemetry.RelationshipIncrementalTriggerKindProducerActivation,
		telemetry.MetricDimensionOutcome:     telemetry.RelationshipMaintenanceOutcomeSuccess,
	}))
	require.Contains(t, logs.String(), `"scope_id":"s"`)
	require.Contains(t, logs.String(), `"generation_id":"g1"`)
	require.Contains(t, logs.String(), `"outcome":"completed"`)
}

func producerHistogramCount(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) uint64 {
	t.Helper()
	var total uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if testutil.HasAttrs(dp.Attributes.ToSlice(), want) {
					total += dp.Count
				}
			}
		}
	}
	return total
}

func TestProducerActivationRunnerClassifiesLeaseLossLockTimeoutAndErrors(t *testing.T) {
	t.Parallel()
	store := &fakeProducerActivationStore{
		queue: []Activation{
			{ScopeID: "s", GenerationID: "g1"},
			{ScopeID: "s", GenerationID: "g2"},
			{ScopeID: "s", GenerationID: "g3"},
		},
		settleEr: map[string][]error{
			"g1": {errors.Join(errors.New("partial reopen"), ErrLeaseLost)},
			"g2": {errors.Join(errors.New("lock wait"), ErrSettleLockTimeout)},
			"g3": {errors.New("connection reset")},
		},
		settles: map[string][]SettleResult{},
	}
	runner, reader, logs := newProducerActivationRunnerForTest(t, store)
	processed, err := runner.RunOnce(context.Background())
	require.NoError(t, err, "one obligation's failure must not stop the cycle")
	require.Equal(t, 3, processed)
	rm := collectProducerActivationMetrics(t, reader)
	require.EqualValues(t, 1, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_settle_total", map[string]string{"outcome": "lease_lost"}))
	require.EqualValues(t, 2, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_settle_total", map[string]string{"outcome": "error"}))
	require.EqualValues(t, 1, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_failures_total", map[string]string{"reason": "settle_lock_timeout"}))
	require.EqualValues(t, 1, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_failures_total", map[string]string{"reason": "settle"}))
	require.Contains(t, logs.String(), "connection reset")
}

func TestProducerActivationRunnerBoundsOneCycleAndRunsHousekeeping(t *testing.T) {
	t.Parallel()
	store := &fakeProducerActivationStore{settles: map[string][]SettleResult{}}
	for i := 0; i < 5; i++ {
		store.queue = append(store.queue, Activation{ScopeID: "s", GenerationID: "g"})
	}
	store.pruned = 4
	store.stats = Stats{
		ByState:       map[string]int64{"pending": 7, "leased": 1, "completed": 2, "obsolete": 0, "inapplicable": 0},
		OldestOpenAge: 90 * time.Second,
	}
	runner, reader, _ := newProducerActivationRunnerForTest(t, store)
	runner.Config.MaxPerCycle = 2
	processed, err := runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, processed, "one cycle claims at most MaxPerCycle obligations")
	require.Len(t, store.queue, 3)
	rm := collectProducerActivationMetrics(t, reader)
	require.EqualValues(t, 4, testutil.CounterValue(t, rm, "eshu_dp_producer_activation_pruned_total", map[string]string{}))
	require.EqualValues(t, 7, testutil.GaugeValue(t, rm, "eshu_dp_producer_activations", map[string]string{"status": "pending"}))
}

func TestProducerActivationRunnerRefusesAnIncompleteConfiguration(t *testing.T) {
	t.Parallel()
	store := &fakeProducerActivationStore{}
	for name, runner := range map[string]*Runner{
		"missing store": {Config: Config{Owner: "consumer-1"}},
		"missing owner": {Store: store},
		"missing both":  {},
	} {
		_, err := runner.RunOnce(context.Background())
		require.Error(t, err, name)
		require.Error(t, runner.Run(context.Background()), name)
	}
}
