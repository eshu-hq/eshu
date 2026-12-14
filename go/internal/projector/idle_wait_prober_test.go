// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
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
