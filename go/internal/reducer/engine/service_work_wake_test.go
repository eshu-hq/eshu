// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubWorkWakeSource struct {
	ch      chan struct{}
	started chan struct{}
	once    sync.Once
}

func newStubWorkWakeSource() *stubWorkWakeSource {
	return &stubWorkWakeSource{
		ch:      make(chan struct{}, 1),
		started: make(chan struct{}),
	}
}

func (s *stubWorkWakeSource) Run(ctx context.Context) error {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	return nil
}

func (s *stubWorkWakeSource) Wake() <-chan struct{} { return s.ch }

func (s *stubWorkWakeSource) Signal() {
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

type wakeTestQueue struct {
	mu           sync.Mutex
	items        []reducercontract.Intent
	emptySignald chan struct{}
	emptyOnce    sync.Once
	acked        chan string
}

func newWakeTestQueue() *wakeTestQueue {
	return &wakeTestQueue{
		emptySignald: make(chan struct{}),
		acked:        make(chan string, 8),
	}
}

func (q *wakeTestQueue) push(intent reducercontract.Intent) {
	q.mu.Lock()
	q.items = append(q.items, intent)
	q.mu.Unlock()
}

func (q *wakeTestQueue) Claim(context.Context) (reducercontract.Intent, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		q.emptyOnce.Do(func() { close(q.emptySignald) })
		return reducercontract.Intent{}, false, nil
	}
	next := q.items[0]
	q.items = q.items[1:]
	return next, true, nil
}

func (q *wakeTestQueue) ClaimBatch(_ context.Context, limit int) ([]reducercontract.Intent, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		q.emptyOnce.Do(func() { close(q.emptySignald) })
		return nil, nil
	}
	if limit > len(q.items) {
		limit = len(q.items)
	}
	batch := append([]reducercontract.Intent(nil), q.items[:limit]...)
	q.items = q.items[limit:]
	return batch, nil
}

func (q *wakeTestQueue) Ack(_ context.Context, intent reducercontract.Intent, _ reducercontract.Result) error {
	q.acked <- intent.IntentID
	return nil
}

func (q *wakeTestQueue) AckBatch(_ context.Context, intents []reducercontract.Intent, _ []reducercontract.Result) error {
	for _, intent := range intents {
		q.acked <- intent.IntentID
	}
	return nil
}

func (q *wakeTestQueue) Fail(context.Context, reducercontract.Intent, error) error { return nil }

type wakeTestExecutor struct{}

func (wakeTestExecutor) Execute(_ context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	return reducercontract.Result{IntentID: intent.IntentID, Domain: intent.Domain, Status: reducercontract.ResultStatusSucceeded}, nil
}

func TestServiceWorkWakeWakesIdleWorkersImmediately(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		workers int
	}{
		{name: "sequential", workers: 1},
		{name: "batch_concurrent", workers: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wakeSrc := newStubWorkWakeSource()
			queue := newWakeTestQueue()
			svc := Service{
				Workers:              tc.workers,
				WorkSource:           queue,
				Executor:             wakeTestExecutor{},
				WorkSink:             queue,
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

			// Bound the startup waits: if the service dies before its
			// workers idle (for example a side runner failing at
			// startup), an unbounded receive hangs the whole package
			// instead of failing this test.
			select {
			case <-wakeSrc.started:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for wake source to start")
			}
			select {
			case <-queue.emptySignald:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for workers to idle on the empty queue")
			}

			start := time.Now()
			queue.push(reducercontract.Intent{
				IntentID:     "wake-item-1",
				ScopeID:      "scope-1",
				GenerationID: "gen-1",
				Domain:       reducercontract.DomainCodeCallMaterialization,
			})
			wakeSrc.Signal()

			select {
			case id := <-queue.acked:
				if id != "wake-item-1" {
					t.Fatalf("acked = %q, want wake-item-1", id)
				}
				if elapsed := time.Since(start); elapsed >= time.Second {
					t.Fatalf("push-wake took %s (expected << 5s fallback poll)", elapsed)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for idle reducer worker to wake on push-wake")
			}
		})
	}
}

func TestServiceWorkWakeFallbackPollRecoversMissedNotification(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("reducer-wake-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	wakeSrc := newStubWorkWakeSource()
	queue := newWakeTestQueue()
	var pushed atomic.Bool
	svc := Service{
		Workers:              1,
		WorkSource:           queue,
		Executor:             wakeTestExecutor{},
		WorkSink:             queue,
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

	// Bound the startup waits: if the service dies before its
	// workers idle (for example a side runner failing at
	// startup), an unbounded receive hangs the whole package
	// instead of failing this test.
	select {
	case <-wakeSrc.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for wake source to start")
	}
	select {
	case <-queue.emptySignald:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for workers to idle on the empty queue")
	}

	// Push work WITHOUT calling wakeSrc.Signal() to simulate a dropped NOTIFY.
	if pushed.CompareAndSwap(false, true) {
		queue.push(reducercontract.Intent{
			IntentID:     "fallback-item-1",
			ScopeID:      "scope-1",
			GenerationID: "gen-1",
			Domain:       reducercontract.DomainCodeCallMaterialization,
		})
	}

	select {
	case id := <-queue.acked:
		if id != "fallback-item-1" {
			t.Fatalf("acked = %q, want fallback-item-1", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fallback poll to recover missed notification")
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
