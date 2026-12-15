// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestProjectorServiceConcurrentIdleWaitNoSpuriousError proves runConcurrent
// stays alive across empty idle waits and returns nil on cancel (non-parallel
// so a broken wait-error branch fails fast before parallel suites spin).
func TestProjectorServiceConcurrentIdleWaitNoSpuriousError(t *testing.T) {
	wakeSrc := newStubProjectorWakeSource()
	queue := newWakeProjectorQueue()
	svc := newWakeHarnessService(2, queue, wakeProjectorRunner{}, wakeSrc, 15*time.Millisecond, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()

	<-wakeSrc.started
	waitFor(t, "concurrent workers reached idle wait", func() bool { return queue.emptyClaims.Load() >= 2 })
	select {
	case err := <-done:
		t.Fatalf("Run() exited during healthy idle wait: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
}

// TestWaitConcurrentIdleGatedAlreadyClosedWokenNeverRecordsFallbackPoll proves
// that an already-closed wake channel (the claim-to-sleep race window) never
// records a spurious fallback poll or arms fallback broadcast even when an
// injected Wait returns immediately (#11941 review F3).
func TestWaitConcurrentIdleGatedAlreadyClosedWokenNeverRecordsFallbackPoll(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	mp := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-closed-woken-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	wakeSrc := newStubProjectorWakeSource()
	svc := Service{
		WorkWake:             wakeSrc,
		FallbackPollInterval: 50 * time.Millisecond,
		Instruments:          instruments,
		Wait: func(ctx context.Context, _ time.Duration) error {
			return ctx.Err()
		},
	}

	woken := make(chan struct{})
	close(woken)
	gate := newFallbackProberGate()

	for i := range 50 {
		var fellBack bool
		waitErr := svc.waitConcurrentIdleGated(context.Background(), 1, woken, gate, &fellBack)
		if waitErr != nil {
			t.Fatalf("iter %d: waitConcurrentIdleGated error = %v, want nil", i, waitErr)
		}
		if fellBack {
			t.Fatalf("iter %d: waitConcurrentIdleGated armed fallback on already-closed woken, want false", i)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	if got := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); got != 0 {
		t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d on already-closed woken, want 0", got)
	}
}

// TestWaitConcurrentIdleGatedInjectedWaitErrorsAndWake proves the s.Wait != nil
// path with an open woken channel propagates Wait errors (never swallowing them),
// arms fallback on clean expiry, and wakes cleanly with zero fallback polls when
// woken closes (#11941 review F6).
func TestWaitConcurrentIdleGatedInjectedWaitErrorsAndWake(t *testing.T) {
	t.Parallel()

	sentinelErr := errors.New("injected wait boom")
	for _, tc := range []struct {
		name    string
		waitErr error
	}{
		{name: "context_canceled", waitErr: context.Canceled},
		{name: "sentinel_error", waitErr: sentinelErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := metric.NewManualReader()
			mp := metric.NewMeterProvider(metric.WithReader(reader))
			defer func() { _ = mp.Shutdown(context.Background()) }()
			instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-wait-err-test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}

			svc := Service{
				WorkWake:             newStubProjectorWakeSource(),
				FallbackPollInterval: 50 * time.Millisecond,
				Instruments:          instruments,
				Wait: func(context.Context, time.Duration) error {
					return tc.waitErr
				},
			}
			woken := make(chan struct{})
			var fellBack bool
			err = svc.waitConcurrentIdleGated(context.Background(), 1, woken, newFallbackProberGate(), &fellBack)
			if !errors.Is(err, tc.waitErr) {
				t.Fatalf("waitConcurrentIdleGated error = %v, want %v", err, tc.waitErr)
			}
			if fellBack {
				t.Fatal("waitConcurrentIdleGated armed fallback on Wait error, want false")
			}

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("Collect metrics: %v", err)
			}
			if got := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); got != 0 {
				t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d on Wait error, want 0", got)
			}
		})
	}

	t.Run("injected_wait_expiry_arms_fallback", func(t *testing.T) {
		t.Parallel()

		reader := metric.NewManualReader()
		mp := metric.NewMeterProvider(metric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-wait-expire-test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		svc := Service{
			WorkWake:             newStubProjectorWakeSource(),
			FallbackPollInterval: 50 * time.Millisecond,
			Instruments:          instruments,
			Wait: func(context.Context, time.Duration) error {
				return nil
			},
		}
		woken := make(chan struct{})
		var fellBack bool
		if err := svc.waitConcurrentIdleGated(context.Background(), 1, woken, newFallbackProberGate(), &fellBack); err != nil {
			t.Fatalf("waitConcurrentIdleGated error = %v, want nil", err)
		}
		if !fellBack {
			t.Fatal("waitConcurrentIdleGated did not arm fallback on injected Wait expiry")
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect metrics: %v", err)
		}
		if got := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); got != 1 {
			t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want 1", got)
		}
	})

	t.Run("woken_closes_during_injected_wait", func(t *testing.T) {
		t.Parallel()

		reader := metric.NewManualReader()
		mp := metric.NewMeterProvider(metric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-wait-wake-test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		entered := make(chan struct{})
		svc := Service{
			WorkWake:             newStubProjectorWakeSource(),
			FallbackPollInterval: 5 * time.Second,
			Instruments:          instruments,
			Wait: func(sleepCtx context.Context, _ time.Duration) error {
				close(entered)
				<-sleepCtx.Done()
				return sleepCtx.Err()
			},
		}
		woken := make(chan struct{})
		go func() {
			<-entered
			close(woken)
		}()

		var fellBack bool
		err = svc.waitConcurrentIdleGated(context.Background(), 1, woken, newFallbackProberGate(), &fellBack)
		if err != nil {
			t.Fatalf("waitConcurrentIdleGated error = %v, want nil on push-wake", err)
		}
		if fellBack {
			t.Fatal("waitConcurrentIdleGated armed fallback on push-wake, want false")
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect metrics: %v", err)
		}
		if got := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); got != 0 {
			t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d on push-wake, want 0", got)
		}
	})
}

// TestWaitConcurrentIdleGatedTimerExpiryAndServiceRunClean exercises the
// production s.Wait == nil timer expiry (arming fallbackArmed and recording one
// fallback poll), verifies Service.Run stays healthy across idle waits and does
// not broadcastNow on non-fallback or post-fallback active claims (#11941).
func TestWaitConcurrentIdleGatedTimerExpiryAndServiceRunClean(t *testing.T) {
	t.Parallel()

	t.Run("timer_expiry_arms_fallback_and_accepts_nil_flag", func(t *testing.T) {
		t.Parallel()

		reader := metric.NewManualReader()
		mp := metric.NewMeterProvider(metric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		instruments, err := telemetry.NewInstruments(mp.Meter("projector-wake-timer-expiry-test"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		svc := Service{
			WorkWake:             newStubProjectorWakeSource(),
			FallbackPollInterval: 10 * time.Millisecond,
			Instruments:          instruments,
		}
		var fellBack bool
		if err := svc.waitConcurrentIdleGated(context.Background(), 1, make(chan struct{}), newFallbackProberGate(), &fellBack); err != nil {
			t.Fatalf("waitConcurrentIdleGated error = %v, want nil", err)
		}
		if !fellBack {
			t.Fatal("waitConcurrentIdleGated did not arm fallback on production timer expiry")
		}
		if err := svc.waitConcurrentIdleGated(context.Background(), 1, make(chan struct{}), newFallbackProberGate(), nil); err != nil {
			t.Fatalf("waitConcurrentIdleGated (nil flag) error = %v, want nil", err)
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect metrics: %v", err)
		}
		if got := sumWorkWakeCounter(rm, "eshu_dp_work_wake_fallback_polls_total"); got != 2 {
			t.Fatalf("eshu_dp_work_wake_fallback_polls_total = %d, want 2", got)
		}
	})

	t.Run("run_concurrent_idle_wait_and_fallback_reset", func(t *testing.T) {
		t.Parallel()

		wakeSrc := newStubProjectorWakeSource()
		queue := newWakeProjectorQueue()
		runner := &holdingRunner{release: make(chan struct{})}
		svc := newWakeHarnessService(2, queue, runner, wakeSrc, 200*time.Millisecond, nil)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- svc.Run(ctx) }()
		var releaseOnce, stopOnce sync.Once
		var runErr error
		stop := func() error {
			releaseOnce.Do(func() { close(runner.release) })
			cancel()
			stopOnce.Do(func() { runErr = <-done })
			return runErr
		}
		defer func() { _ = stop() }()

		<-wakeSrc.started
		waitFor(t, "both workers polled empty", func() bool { return queue.emptyClaims.Load() >= 2 })

		// 1) Push-wake item-1 while pool is idle -> claims item-1 (active), sibling wakes and polls empty once.
		queue.push(ScopeGenerationWork{Generation: scope.ScopeGeneration{GenerationID: "gen-pw-1"}})
		wakeSrc.Signal()
		waitFor(t, "item-1 running and sibling re-parked", func() bool {
			return runner.running.Load() == 1 && queue.emptyClaims.Load() >= 3
		})
		baseAfterPushWake := queue.emptyClaims.Load()

		// Release item-1 with item-2 queued (no NOTIFY): worker 0 claims item-2 directly while active.
		// Because item-1 was a push-wake (not fallback), fallbackArmed stayed false and sibling must stay parked.
		queue.push(ScopeGenerationWork{Generation: scope.ScopeGeneration{GenerationID: "gen-pw-2"}})
		releaseOnce.Do(func() { close(runner.release) })
		for i := range 2 {
			select {
			case <-queue.acked:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for push-wake ack %d", i+1)
			}
		}
		time.Sleep(30 * time.Millisecond)
		if got := queue.emptyClaims.Load(); got > baseAfterPushWake+1 {
			t.Fatalf("emptyClaims jumped from %d to %d on non-fallback active claim (spurious broadcastNow?)", baseAfterPushWake, got)
		}

		// 2) Let one fallback expiry recover item-3 (broadcastNow wakes sibling once),
		// then verify consecutive item-4 (claimed without empty wait) does NOT broadcastNow again.
		queue.push(ScopeGenerationWork{Generation: scope.ScopeGeneration{GenerationID: "gen-fb-3"}})
		select {
		case <-queue.acked:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for fallback-claimed gen-fb-3")
		}
		waitFor(t, "workers re-parked after fallback", func() bool { return queue.emptyClaims.Load() >= baseAfterPushWake+3 })
		baseBeforeConsecutive := queue.emptyClaims.Load()
		queue.push(ScopeGenerationWork{Generation: scope.ScopeGeneration{GenerationID: "gen-fb-4"}})
		wakeSrc.Signal()
		select {
		case <-queue.acked:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for gen-fb-4")
		}
		time.Sleep(30 * time.Millisecond)
		if got := queue.emptyClaims.Load(); got > baseBeforeConsecutive+2 {
			t.Fatalf("emptyClaims jumped from %d to %d after fallback reset", baseBeforeConsecutive, got)
		}

		select {
		case err := <-done:
			t.Fatalf("Run() exited early during idle wait: %v", err)
		default:
		}
		if err := stop(); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	})
}

// TestProjectorServiceWorkWakeCancelClean proves ctx cancellation drains all
// workers — including parked non-prober idle waiters — with no goroutine or
// timer left behind (#11941, -race).
func TestProjectorServiceWorkWakeCancelClean(t *testing.T) {
	t.Parallel()

	wakeSrc := newStubProjectorWakeSource()
	queue := newWakeProjectorQueue()
	svc := newWakeHarnessService(4, queue, wakeProjectorRunner{}, wakeSrc, 50*time.Millisecond, nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()

	<-wakeSrc.started
	<-queue.emptySignald
	time.Sleep(150 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil after cancel", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Run to return after ctx cancel (goroutine leak?)")
	}
}
