// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubProjectorWakeSource struct {
	ch      chan struct{}
	started chan struct{}
	once    sync.Once
}

func newStubProjectorWakeSource() *stubProjectorWakeSource {
	return &stubProjectorWakeSource{
		ch:      make(chan struct{}, 1),
		started: make(chan struct{}),
	}
}

func (s *stubProjectorWakeSource) Run(ctx context.Context) error {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	return nil
}

func (s *stubProjectorWakeSource) Wake() <-chan struct{} { return s.ch }

func (s *stubProjectorWakeSource) Signal() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

type wakeProjectorQueue struct {
	mu           sync.Mutex
	items        []ScopeGenerationWork
	emptySignald chan struct{}
	emptyOnce    sync.Once
	acked        chan string
	totalClaims  atomic.Int64
	emptyClaims  atomic.Int64
}

func newWakeProjectorQueue() *wakeProjectorQueue {
	return &wakeProjectorQueue{
		emptySignald: make(chan struct{}),
		acked:        make(chan string, 8),
	}
}

func (q *wakeProjectorQueue) push(work ScopeGenerationWork) {
	q.mu.Lock()
	q.items = append(q.items, work)
	q.mu.Unlock()
}

func (q *wakeProjectorQueue) Claim(context.Context) (ScopeGenerationWork, bool, error) {
	q.totalClaims.Add(1)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		q.emptyClaims.Add(1)
		q.emptyOnce.Do(func() { close(q.emptySignald) })
		return ScopeGenerationWork{}, false, nil
	}
	next := q.items[0]
	q.items = q.items[1:]
	return next, true, nil
}

func (q *wakeProjectorQueue) Ack(_ context.Context, work ScopeGenerationWork, _ runtime.Result) error {
	q.acked <- work.Generation.GenerationID
	return nil
}

func (q *wakeProjectorQueue) Fail(context.Context, ScopeGenerationWork, error) error { return nil }

type wakeProjectorFactStore struct{}

func (wakeProjectorFactStore) LoadProjectionFacts(context.Context, ScopeGenerationWork) (ProjectionFacts, error) {
	return ProjectionFacts{}, nil
}

type wakeProjectorRunner struct{}

func (wakeProjectorRunner) Project(context.Context, scope.IngestionScope, scope.ScopeGeneration, []facts.Envelope) (runtime.Result, error) {
	return runtime.Result{}, nil
}

type wakeProjectorFence struct{}

func (wakeProjectorFence) ReadDeltaBaseline(context.Context, ScopeGenerationWork) (DeltaBaselineState, error) {
	return DeltaBaselineState{TargetFound: true}, nil
}

func (wakeProjectorFence) RefuseDeltaBaseline(context.Context, ScopeGenerationWork, DeltaBaselineRefusal) error {
	return nil
}

func (wakeProjectorFence) MarkProjectionWriteStarted(context.Context, ScopeGenerationWork) error {
	return nil
}

func TestProjectorServiceWorkWakeWakesIdleWorkersImmediately(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		workers int
	}{
		{name: "sequential", workers: 1},
		{name: "concurrent", workers: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wakeSrc := newStubProjectorWakeSource()
			queue := newWakeProjectorQueue()
			svc := Service{
				Workers:              tc.workers,
				WorkSource:           queue,
				FactStore:            wakeProjectorFactStore{},
				Runner:               wakeProjectorRunner{},
				WorkSink:             queue,
				DeltaBaselineFence:   wakeProjectorFence{},
				WriteMarker:          wakeProjectorFence{},
				WorkWake:             wakeSrc,
				FallbackPollInterval: 5 * time.Second,
			}

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- svc.Run(ctx) }()
			defer func() {
				cancel()
				<-done
			}()

			<-wakeSrc.started
			<-queue.emptySignald

			start := time.Now()
			queue.push(ScopeGenerationWork{
				Scope:      scope.IngestionScope{ScopeID: "scope-1"},
				Generation: scope.ScopeGeneration{GenerationID: "gen-wake-1"},
			})
			wakeSrc.Signal()

			select {
			case genID := <-queue.acked:
				if genID != "gen-wake-1" {
					t.Fatalf("acked = %q, want gen-wake-1", genID)
				}
				if elapsed := time.Since(start); elapsed >= time.Second {
					t.Fatalf("push-wake took %s (expected << 5s fallback poll)", elapsed)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for idle projector worker to wake on push-wake")
			}
		})
	}
}

func TestProjectorServiceWorkWakeFallbackPollRecoversMissedNotification(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	wakeSrc := newStubProjectorWakeSource()
	queue := newWakeProjectorQueue()
	svc := Service{
		Workers:              1,
		WorkSource:           queue,
		FactStore:            wakeProjectorFactStore{},
		Runner:               wakeProjectorRunner{},
		WorkSink:             queue,
		DeltaBaselineFence:   wakeProjectorFence{},
		WriteMarker:          wakeProjectorFence{},
		WorkWake:             wakeSrc,
		FallbackPollInterval: 40 * time.Millisecond,
		Instruments:          instruments,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	<-wakeSrc.started
	<-queue.emptySignald

	// Push work WITHOUT calling wakeSrc.Signal() to simulate a dropped NOTIFY.
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-1"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-fallback-1"},
	})

	select {
	case genID := <-queue.acked:
		if genID != "gen-fallback-1" {
			t.Fatalf("acked = %q, want gen-fallback-1", genID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for projector fallback poll to recover missed notification")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var fallbackCount int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_work_wake_fallback_polls_total" {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					fallbackCount += dp.Value
				}
			}
		}
	}
	if fallbackCount < 1 {
		t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want >= 1", fallbackCount)
	}
}

// newWakeHarnessService wires a Service over the stub wake harness so each
// single-prober test declares only what varies by case.
func newWakeHarnessService(workers int, queue *wakeProjectorQueue, runner ProjectionRunner, wakeSrc *stubProjectorWakeSource, interval time.Duration, instruments *telemetry.Instruments) Service {
	return Service{
		Workers:              workers,
		WorkSource:           queue,
		FactStore:            wakeProjectorFactStore{},
		Runner:               runner,
		WorkSink:             queue,
		DeltaBaselineFence:   wakeProjectorFence{},
		WriteMarker:          wakeProjectorFence{},
		WorkWake:             wakeSrc,
		FallbackPollInterval: interval,
		Instruments:          instruments,
	}
}

// sumWorkWakeCounter totals one int64 counter across all scopes in a manual
// reader collection.
func sumWorkWakeCounter(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// TestProjectorServiceWorkWakeSingleFallbackProber proves idle fallback-poll probing
// is O(1) per interval, not O(Workers) (#11941 Defect A): with N idle workers and
// no NOTIFY traffic, empty Claims and fallback polls stay near one prober's polls.
func TestProjectorServiceWorkWakeSingleFallbackProber(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{4, 8} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			t.Parallel()

			reader := metric.NewManualReader()
			mp := metric.NewMeterProvider(metric.WithReader(reader))
			defer func() { _ = mp.Shutdown(context.Background()) }()
			instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-prober-test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}

			wakeSrc := newStubProjectorWakeSource()
			queue := newWakeProjectorQueue()
			const interval = 50 * time.Millisecond
			svc := newWakeHarnessService(workers, queue, wakeProjectorRunner{}, wakeSrc, interval, instruments)

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- svc.Run(ctx) }()
			defer func() {
				cancel()
				<-done
			}()

			<-wakeSrc.started
			// Wait until every worker has polled once, then measure one fixed
			// window with zero NOTIFY traffic.
			waitFor(t, "all workers idle", func() bool { return queue.totalClaims.Load() >= int64(workers) })
			baseEmpty := queue.emptyClaims.Load()
			const window = 400 * time.Millisecond
			time.Sleep(window)
			emptyDuringWindow := queue.emptyClaims.Load() - baseEmpty

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("Collect metrics: %v", err)
			}
			fallbackPolls := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total")
			t.Logf("workers=%d window=%s interval=%s emptyClaims=%d fallbackPolls=%d",
				workers, window, interval, emptyDuringWindow, fallbackPolls)

			// One prober polls ~window/interval times; N independent workers would
			// issue workers*(window/interval) empty claims per window.
			maxEmpty := int64(workers) + int64(window/interval) + 4
			if emptyDuringWindow > maxEmpty {
				t.Fatalf("empty Claims in window = %d, want <= %d (O(1) per interval, not O(workers))",
					emptyDuringWindow, maxEmpty)
			}
			maxPolls := int64(window/interval) + 4
			if fallbackPolls > maxPolls {
				t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want <= %d (single prober)",
					fallbackPolls, maxPolls)
			}
			if fallbackPolls < 1 {
				t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want >= 1 (liveness)", fallbackPolls)
			}
		})
	}
}

// TestProjectorServiceWorkWakeProberHandoffAntiStarvation proves an idle
// sibling takes over fallback probing when the active prober claims work and
// blocks on a long projection: a second item arriving WITHOUT a NOTIFY must
// still be claimed within a small multiple of the fallback interval (#11941).
func TestProjectorServiceWorkWakeProberHandoffAntiStarvation(t *testing.T) {
	t.Parallel()

	wakeSrc := newStubProjectorWakeSource()
	queue := newWakeProjectorQueue()
	runner := &holdingRunner{release: make(chan struct{})}
	svc := newWakeHarnessService(2, queue, runner, wakeSrc, 50*time.Millisecond, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	<-wakeSrc.started
	<-queue.emptySignald

	// First item arrives with no NOTIFY; the fallback prober claims it and the
	// runner blocks, simulating a long projection.
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-handoff"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-handoff-1"},
	})
	waitFor(t, "first claim blocking in the runner", func() bool { return runner.running.Load() == 1 })

	// Second item arrives with no NOTIFY while the prober is busy: an idle
	// sibling must take over probing and claim it promptly.
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-handoff"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-handoff-2"},
	})
	waitFor(t, "handoff sibling claiming the second item", func() bool { return runner.running.Load() == 2 })

	close(runner.release)
	for i := 0; i < 2; i++ {
		select {
		case <-queue.acked:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for handoff ack %d", i+1)
		}
	}
}

// TestProjectorServiceWorkWakeDroppedNotifyBurstWakesSiblings proves a
// fallback-prober claim after a dropped NOTIFY wakes idle siblings at once
// (broadcastNow even while the pool is active), so a multi-item burst runs
// concurrently instead of serializing through one prober (#11941).
func TestProjectorServiceWorkWakeDroppedNotifyBurstWakesSiblings(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-burst-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	wakeSrc := newStubProjectorWakeSource()
	queue := newWakeProjectorQueue()
	runner := &holdingRunner{release: make(chan struct{})}
	svc := newWakeHarnessService(3, queue, runner, wakeSrc, 120*time.Millisecond, instruments)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()
	var releaseOnce, waitOnce sync.Once
	var runErr error
	stop := func() error {
		releaseOnce.Do(func() { close(runner.release) })
		cancel()
		waitOnce.Do(func() { runErr = <-done })
		return runErr
	}
	defer func() { _ = stop() }()

	<-wakeSrc.started
	waitFor(t, "all three workers polled empty", func() bool { return queue.emptyClaims.Load() >= 3 })

	// Seed one push-waked item so the pool is active when the burst lands with
	// no NOTIFY (activity.active() is true at the fallback claim).
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-burst"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-burst-seed"},
	})
	wakeSrc.Signal()
	waitFor(t, "seed running and both siblings polled empty", func() bool {
		return runner.running.Load() == 1 && queue.emptyClaims.Load() >= 5
	})

	// Flush any micro-window where a sibling captured woken before the seed
	// winner's first-claim wake.broadcast() closed it (#13225).
	beforeQuiesce := queue.emptyClaims.Load()
	wakeSrc.Signal()
	waitFor(t, "both siblings quiesced after signal", func() bool {
		return queue.emptyClaims.Load() >= beforeQuiesce+2
	})

	// The burst arrives with the NOTIFY dropped: every item must still start
	// promptly and run concurrently after a single fallback expiry.
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-burst"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-burst-1"},
	})
	queue.push(ScopeGenerationWork{
		Scope:      scope.IngestionScope{ScopeID: "scope-burst"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-burst-2"},
	})
	waitFor(t, "burst running concurrently on siblings", func() bool { return runner.peak.Load() >= 3 })

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	if polls := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); polls != 1 {
		t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want 1 (broadcastNow wakes siblings after first fallback)", polls)
	}

	if err := stop(); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
}
