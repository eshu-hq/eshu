// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestWaitConcurrentIdleGatedAlreadyClosedWokenNeverRecordsFallbackPoll proves
// that an already-closed wake channel (the claim-to-sleep race window) never
// records a spurious fallback poll or returns fallbackExpired=true even when an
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
		fellBack, waitErr := svc.waitConcurrentIdleGated(context.Background(), 1, woken, gate)
		if waitErr != nil {
			t.Fatalf("iter %d: waitConcurrentIdleGated error = %v, want nil", i, waitErr)
		}
		if fellBack {
			t.Fatalf("iter %d: waitConcurrentIdleGated fallbackExpired = true on already-closed woken, want false", i)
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
// path with an open woken channel propagates Wait errors (never swallowing them)
// and wakes cleanly with zero fallback polls when woken closes (#11941 review F6).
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
			fellBack, err := svc.waitConcurrentIdleGated(context.Background(), 1, woken, newFallbackProberGate())
			if !errors.Is(err, tc.waitErr) {
				t.Fatalf("waitConcurrentIdleGated error = %v, want %v", err, tc.waitErr)
			}
			if fellBack {
				t.Fatal("waitConcurrentIdleGated fallbackExpired = true on Wait error, want false")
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

		fellBack, err := svc.waitConcurrentIdleGated(context.Background(), 1, woken, newFallbackProberGate())
		if err != nil {
			t.Fatalf("waitConcurrentIdleGated error = %v, want nil on push-wake", err)
		}
		if fellBack {
			t.Fatal("waitConcurrentIdleGated fallbackExpired = true on push-wake, want false")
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
