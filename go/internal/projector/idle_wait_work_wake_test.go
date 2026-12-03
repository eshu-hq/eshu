// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"sync"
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
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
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
