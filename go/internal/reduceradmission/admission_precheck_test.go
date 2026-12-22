// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reduceradmission

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type precheckDepthStub struct {
	queueDepth        int64
	graphTimeoutDepth int64
	queueErr          error
	graphErr          error
	queueCalls        atomic.Int64
	graphCalls        atomic.Int64
}

func (s *precheckDepthStub) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	s.queueCalls.Add(1)
	if s.queueErr != nil {
		return nil, s.queueErr
	}
	return map[string]map[string]int64{"reducer": {"pending": s.queueDepth}}, nil
}

func (s *precheckDepthStub) ReducerGraphWriteTimeoutDepth(context.Context) (int64, error) {
	s.graphCalls.Add(1)
	if s.graphErr != nil {
		return 0, s.graphErr
	}
	return s.graphTimeoutDepth, nil
}

type precheckNoopInnerWriter struct{}

func (precheckNoopInnerWriter) Enqueue(_ context.Context, intents []runtime.ReducerIntent) (runtime.IntentResult, error) {
	return runtime.IntentResult{Count: len(intents)}, nil
}

func TestCheckAdmissionHighWaterFailsFastWithoutSleeping(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	depths := &precheckDepthStub{queueDepth: 10500}
	sleepCalls := 0
	var gotReason string
	var gotDepth int64

	cfg := reducerAdmissionConfig{
		HighWaterMark: 10000,
		PollInterval:  time.Second,
		MaxWait:       5 * time.Minute,
	}
	holder := newAdmissionDepthHolder(depths, cfg, func() time.Time { return now }, nil)
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config:      cfg,
		deferral:    newAdmissionDeferralState(),
		holder:      holder,
		now:         func() time.Time { return now },
		sleep: func(context.Context, time.Duration) error {
			sleepCalls++
			return nil
		},
		failureClassSink: func(_ context.Context, reason, _ string, depth int64, _ int) {
			gotReason = reason
			gotDepth = depth
		},
	}

	err := w.CheckAdmission(context.Background())
	if !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("CheckAdmission() error = %v, want errors.Is ErrReducerAdmissionTimeout", err)
	}
	if sleepCalls != 0 {
		t.Fatalf("sleep calls = %d, want 0 (pre-check must not park)", sleepCalls)
	}
	if gotReason != admissionDeferralReasonHighWater || gotDepth != 10500 {
		t.Fatalf("recorded deferral = (%q, %d), want (%q, 10500)", gotReason, gotDepth, admissionDeferralReasonHighWater)
	}
	if !failure.IsRetryable(err) {
		t.Fatal("CheckAdmission() error must be retryable")
	}
	var admErr failure.AdmissionTimeoutError
	if !errors.As(err, &admErr) || !admErr.IsAdmissionTimeout() {
		t.Fatalf("CheckAdmission() error %T does not satisfy failure.AdmissionTimeoutError", err)
	}
	classified := failure.ClassifyFailure(err, "projector")
	if classified.FailureClass != failure.FailureClassAdmissionTimeout {
		t.Fatalf("ClassifyFailure().FailureClass = %q, want %q", classified.FailureClass, failure.FailureClassAdmissionTimeout)
	}
	if holder.window() != time.Second {
		t.Fatalf("holder backoff window = %v, want 1s after deferral", holder.window())
	}
}

func TestCheckAdmissionGraphWritePressureCheckedBeforeHighWaterAndSharesHysteresis(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	depths := &precheckDepthStub{queueDepth: 20000, graphTimeoutDepth: 500}
	var reasons []string
	var classes []string

	cfg := reducerAdmissionConfig{
		HighWaterMark:         10000,
		RetryingHighWaterMark: 500,
		RetryingLowWaterMark:  100,
		PollInterval:          time.Second,
		MaxWait:               5 * time.Minute,
	}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config:      cfg,
		deferral:    newAdmissionDeferralState(),
		now:         func() time.Time { return now },
		failureClassSink: func(_ context.Context, reason, failureClass string, _ int64, _ int) {
			reasons = append(reasons, reason)
			classes = append(classes, failureClass)
		},
	}

	if err := w.CheckAdmission(context.Background()); !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("first CheckAdmission() error = %v, want ErrReducerAdmissionTimeout", err)
	}
	if len(reasons) != 1 || reasons[0] != admissionDeferralReasonGraphWritePressure || classes[0] != admissionGraphWriteTimeoutFailureClass {
		t.Fatalf("first deferral = (%v, %v), want graph_write_pressure / graph_write_timeout", reasons, classes)
	}
	if depths.queueCalls.Load() != 0 {
		t.Fatalf("QueueDepths calls = %d, want 0 when graph_write_pressure triggers first", depths.queueCalls.Load())
	}

	// Hysteresis remains latched between low-water (100) and high-water (500),
	// even after total queue depth falls below 10000.
	depths.queueDepth = 50
	depths.graphTimeoutDepth = 250
	if err := w.CheckAdmission(context.Background()); !errors.Is(err, ErrReducerAdmissionTimeout) {
		t.Fatalf("hysteresis CheckAdmission() error = %v, want ErrReducerAdmissionTimeout", err)
	}

	// Dropping below low-water (100) releases hysteresis and admits.
	depths.graphTimeoutDepth = 50
	if err := w.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("recovered CheckAdmission() error = %v, want nil", err)
	}
}

func TestCheckAdmissionDepthReadErrorFailsOpen(t *testing.T) {
	t.Parallel()

	depths := &precheckDepthStub{queueErr: errors.New("replica unavailable")}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config: reducerAdmissionConfig{
			HighWaterMark: 10000,
			PollInterval:  time.Second,
			MaxWait:       5 * time.Minute,
		},
		deferral: newAdmissionDeferralState(),
	}

	if err := w.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("CheckAdmission() on depth read error = %v, want nil (fail open)", err)
	}
}

func TestCheckAdmissionCanceledContextReturnsContextError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	depths := &precheckDepthStub{queueErr: context.Canceled}
	w := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config: reducerAdmissionConfig{
			HighWaterMark: 10000,
			PollInterval:  time.Second,
			MaxWait:       5 * time.Minute,
		},
		deferral: newAdmissionDeferralState(),
	}

	if err := w.CheckAdmission(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckAdmission(canceled) = %v, want context.Canceled", err)
	}
}

func TestAdmissionPrecheckerFromWriterRespectsGlobalGateEnablement(t *testing.T) {
	t.Parallel()

	if got := AdmissionPrecheckerFromWriter(precheckNoopInnerWriter{}); got != nil {
		t.Fatalf("AdmissionPrecheckerFromWriter(unwrapped) = %T, want nil", got)
	}

	// Source-leg-only writer (global marks zero) must return untyped nil.
	sourceOnly := reducerAdmissionWriter{
		inner:        precheckNoopInnerWriter{},
		depthReader:  &precheckDepthStub{},
		sourceConfig: workflow.SourceBackpressureConfig{EngageAge: time.Hour, ReleaseAge: 15 * time.Minute, DepthFloor: 25, GrantDelay: 2 * time.Second, MaxEngagement: 30 * time.Minute},
	}
	if got := AdmissionPrecheckerFromWriter(sourceOnly); got != nil {
		t.Fatalf("AdmissionPrecheckerFromWriter(source-only) = %T, want nil", got)
	}

	// Enabled global gate returns non-nil prechecker sharing the writer's state.
	enabled := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: &precheckDepthStub{queueDepth: 100},
		config:      reducerAdmissionConfig{HighWaterMark: 10000, PollInterval: time.Second, MaxWait: 5 * time.Minute},
		deferral:    newAdmissionDeferralState(),
	}
	prechecker := AdmissionPrecheckerFromWriter(enabled)
	if prechecker == nil {
		t.Fatal("AdmissionPrecheckerFromWriter(enabled) = nil, want non-nil")
	}
	if err := prechecker.CheckAdmission(context.Background()); err != nil {
		t.Fatalf("CheckAdmission(below mark) = %v, want nil", err)
	}
}

type blockingContentionDepthStub struct {
	mu         sync.Mutex
	queueDepth int64
	entered    chan struct{}
	release    chan struct{}
	queueCalls atomic.Int64
}

func (s *blockingContentionDepthStub) armGate() (<-chan struct{}, chan struct{}) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	s.mu.Lock()
	s.entered = entered
	s.release = release
	s.mu.Unlock()
	return entered, release
}

func (s *blockingContentionDepthStub) QueueDepths(context.Context) (map[string]map[string]int64, error) {
	s.queueCalls.Add(1)
	s.mu.Lock()
	entered := s.entered
	release := s.release
	s.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if release != nil {
		<-release
	}
	s.mu.Lock()
	d := s.queueDepth
	s.mu.Unlock()
	return map[string]map[string]int64{"reducer": {"pending": d}}, nil
}

func (s *blockingContentionDepthStub) ReducerGraphWriteTimeoutDepth(context.Context) (int64, error) {
	return 0, nil
}

func (s *blockingContentionDepthStub) setDepth(d int64) {
	s.mu.Lock()
	s.queueDepth = d
	s.mu.Unlock()
}

// TestCheckAdmissionConcurrentContentionSharesReadAndAdvancesBackoffOnce proves
// that N concurrent projector workers calling CheckAdmission under a forced
// high_water backlog share one single-flight depth read per backoff window,
// advance holder backoff once per read (never N times per waiter), fail fast
// without sleeping, and recover cleanly when depth drops below the mark.
func TestCheckAdmissionConcurrentContentionSharesReadAndAdvancesBackoffOnce(t *testing.T) {
	t.Parallel()

	const workers = 16
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	depths := &blockingContentionDepthStub{queueDepth: 12000}
	var sleepCalls atomic.Int64
	var deferralCount atomic.Int64

	cfg := reducerAdmissionConfig{
		HighWaterMark: 10000,
		PollInterval:  time.Second,
		MaxWait:       5 * time.Minute,
	}
	holder := newAdmissionDepthHolder(depths, cfg, getNow, nil)
	writer := reducerAdmissionWriter{
		inner:       precheckNoopInnerWriter{},
		depthReader: depths,
		config:      cfg,
		deferral:    newAdmissionDeferralState(),
		holder:      holder,
		now:         getNow,
		sleep: func(context.Context, time.Duration) error {
			sleepCalls.Add(1)
			return nil
		},
		failureClassSink: func(context.Context, string, string, int64, int) {
			deferralCount.Add(1)
		},
	}

	runWave := func(wantDeferred bool) {
		t.Helper()
		entered, release := depths.armGate()
		start := make(chan struct{})
		errs := make([]error, workers)
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()
				<-start
				errs[idx] = writer.CheckAdmission(context.Background())
			}(i)
		}
		close(start)
		<-entered
		close(release)
		wg.Wait()
		for i, err := range errs {
			if wantDeferred {
				if !errors.Is(err, ErrReducerAdmissionTimeout) {
					t.Fatalf("worker %d err = %v, want ErrReducerAdmissionTimeout", i, err)
				}
			} else if err != nil {
				t.Fatalf("worker %d err = %v, want nil", i, err)
			}
		}
		if got := sleepCalls.Load(); got != 0 {
			t.Fatalf("sleepCalls = %d, want 0", got)
		}
	}

	// Wave 1: 16 concurrent workers share 1 DB read; backoff sets to 1s (not 16x).
	runWave(true)
	if got := depths.queueCalls.Load(); got != 1 {
		t.Fatalf("wave 1 QueueDepths calls = %d, want 1 shared read across %d workers", got, workers)
	}
	if got := holder.window(); got != time.Second {
		t.Fatalf("wave 1 holder window = %v, want 1s (must advance once per read, not per waiter)", got)
	}
	if got := sleepCalls.Load(); got != 0 {
		t.Fatalf("sleepCalls = %d, want 0", got)
	}
	if got := deferralCount.Load(); got != workers {
		t.Fatalf("deferralCount = %d, want %d", got, workers)
	}

	// Wave 2: advance past 1s window; 16 workers trigger 1 more shared read and backoff doubles once to 2s.
	advance(time.Second + time.Millisecond)
	runWave(true)
	if got := depths.queueCalls.Load(); got != 2 {
		t.Fatalf("wave 2 QueueDepths calls = %d, want 2", got)
	}
	if got := holder.window(); got != 2*time.Second {
		t.Fatalf("wave 2 holder window = %v, want 2s", got)
	}

	// Wave 3: drop depth below high-water and advance past 2s window; all 16 admit on 1 read and reset backoff.
	depths.setDepth(100)
	advance(2*time.Second + time.Millisecond)
	runWave(false)
	if got := depths.queueCalls.Load(); got != 3 {
		t.Fatalf("wave 3 QueueDepths calls = %d, want 3", got)
	}
	if got := holder.window(); got != time.Second {
		t.Fatalf("wave 3 holder window = %v, want 1s after admit reset", got)
	}
}
