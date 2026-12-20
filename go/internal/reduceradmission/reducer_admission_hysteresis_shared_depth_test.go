// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reduceradmission

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestReducerAdmissionHysteresisAndHighWaterWithSharedDepthCatchesSpikesWithoutOscillationOrStarvation
// pins the combined #11233 + #10882 admission contract under bounded-age depth
// sharing (holder != nil):
//  1. Concurrent workers admitting below marks share one read per PollInterval.
//  2. A graph-write-timeout spike (>= RetryingHighWaterMark) engages hysteresis,
//     holds deferral across the [RetryingLowWaterMark, RetryingHighWaterMark)
//     recovery band without flapping/oscillating, and shares single-flight
//     backoff reads across all waiting workers.
//  3. When retrying pressure clears (< RetryingLowWaterMark) while total reducer
//     depth is still at/above HighWaterMark, high-water backpressure immediately
//     catches and continues deferring without leaking intents.
//  4. Once total depth drops below HighWaterMark (even with retrying depth
//     sitting inside [RetryingLowWaterMark, RetryingHighWaterMark)), every
//     concurrent waiter releases cleanly (zero starvation), backoff resets to 0,
//     and a second high-water spike just past PollInterval is caught immediately
//     rather than hidden behind the prior 4s/8s/10s deferral backoff window.
func TestReducerAdmissionHysteresisAndHighWaterWithSharedDepthCatchesSpikesWithoutOscillationOrStarvation(t *testing.T) {
	t.Parallel()

	const (
		workers      = 6
		highWater    = int64(10_000)
		retryingHigh = int64(500)
		retryingLow  = int64(100)
	)
	clock := newVirtualClock()

	// Phase timeline driven by virtual elapsed time from t0:
	//   [0s, 1s]:       calm (queue=2000, pressure=20) -> immediate shared admit
	//   (1s, 2.5s]:     pressure spike (queue=4000, pressure=600 >= 500) -> graph_write_pressure latches
	//   (2.5s, 4.5s]:   hysteresis band (queue=4000 < 10000, pressure=250 in [100, 500)) -> ONLY low-water hysteresis holds!
	//   (4.5s, 8.5s]:   pressure clears (<100), total queue now spiked (queue=11500 >= 10000, pressure=40) -> high_water holds
	//   (8.5s, 17.0s]:  queue drains (queue=3500 < 10000, pressure=180 in [100, 500)) -> hysteresis stays released, all waiters admit & reset backoff
	//   (17.0s, 19.0s]: second sudden queue spike (queue=10500 >= 10000, pressure=30) -> fresh read past 1s PollInterval catches spike immediately
	//   > 19.0s:        second spike drains (queue=1200, pressure=10) -> final release
	reader := newClockedDepthReader(clock, func(elapsed time.Duration) int64 {
		switch {
		case elapsed <= time.Second:
			return 2_000
		case elapsed <= 4500*time.Millisecond:
			return 4_000
		case elapsed <= 8500*time.Millisecond:
			return 11_500
		case elapsed <= 17*time.Second:
			return 3_500
		case elapsed <= 19*time.Second:
			return 10_500
		default:
			return 1_200
		}
	})
	reader.graphWriteTimeout = func(elapsed time.Duration) int64 {
		switch {
		case elapsed <= time.Second:
			return 20
		case elapsed <= 2500*time.Millisecond:
			return 600
		case elapsed <= 4500*time.Millisecond:
			return 250
		case elapsed <= 8500*time.Millisecond:
			return 40
		case elapsed <= 17*time.Second:
			return 180 // above low-water 100, below high-water 500: must NOT re-latch!
		default:
			return 30
		}
	}

	cfg := reducerAdmissionConfig{
		HighWaterMark:         highWater,
		RetryingHighWaterMark: retryingHigh,
		RetryingLowWaterMark:  retryingLow,
		PollInterval:          time.Second,
		MaxWait:               2 * time.Minute,
	}
	writer, inner := newSharedDepthWriter(reader, clock, cfg)

	var reasonsMu sync.Mutex
	var reasons []string
	writer.failureClassSink = func(_ context.Context, reason, _ string, _ int64, _ int) {
		reasonsMu.Lock()
		reasons = append(reasons, reason)
		reasonsMu.Unlock()
	}

	// Phase 1: calm burst at t=0s shares 1 read across all workers.
	for i, o := range runEnqueuers(t, writer, clock, workers) {
		if o.err != nil {
			t.Fatalf("calm worker %d error = %v, want nil", i, o.err)
		}
	}
	if got := reader.queueReads.Load(); got != 1 {
		t.Fatalf("calm queue reads = %d, want 1", got)
	}
	if got := reader.pressureReads.Load(); got != 1 {
		t.Fatalf("calm pressure reads = %d, want 1", got)
	}

	// Advance past maxAge (1s + 1ns -> t ≈ 1.000000001s) into the spike.
	// Schedule across backoff steps from t ≈ 1s:
	//   read @ 1.0s: pressure=600 -> graph_write_pressure (backoff=1s, wake 2.0s)
	//   read @ 2.0s: pressure=600 -> graph_write_pressure (backoff=2s, wake 4.0s)
	//   read @ 4.0s: pressure=250 -> hysteresis holds graph_write_pressure (backoff=4s, wake 8.0s)
	//   read @ 8.0s: pressure=40 (<100, releases!) + queue=11500 (>=10000) -> high_water holds (backoff=8s, wake 16.0s)
	//   read @ 16.0s: pressure=180 (does NOT re-latch!) + queue=3500 (<10000) -> all 6 workers ADMIT, backoff resets to 0!
	clock.Advance(time.Second + time.Nanosecond)
	spikeStart := clock.Now()
	var admittedDuringSpike atomic.Int64
	outcomes := runEnqueuers(t, writer, clock, workers)
	for i, o := range outcomes {
		if o.err != nil {
			t.Fatalf("spike worker %d error = %v, want clean release without starvation", i, o.err)
		}
		// Total elapsed from t0 must be > 8.5s (cannot leak while either gate holds).
		totalElapsed := spikeStart.Add(o.elapsed).Sub(spikeStart.Add(-(time.Second + time.Nanosecond)))
		if totalElapsed <= 8500*time.Millisecond {
			admittedDuringSpike.Add(1)
		}
	}
	if leaked := admittedDuringSpike.Load(); leaked != 0 {
		t.Fatalf("%d workers admitted while spike/hysteresis was active (oscillation/leak)", leaked)
	}
	if got := inner.calls.Load(); got != 2*workers {
		t.Fatalf("inner enqueues after first spike release = %d, want %d (no starvation)", got, 2*workers)
	}
	if got := holderBackoff(writer.holder); got != 0 {
		t.Fatalf("holder backoff after release = %s, want 0", got)
	}

	reasonsMu.Lock()
	sawPressure, sawHighWater := false, false
	for _, r := range reasons {
		if r == admissionDeferralReasonGraphWritePressure {
			sawPressure = true
		}
		if r == admissionDeferralReasonHighWater {
			sawHighWater = true
		}
	}
	reasons = nil
	reasonsMu.Unlock()
	if !sawPressure || !sawHighWater {
		t.Fatalf("deferral reasons sawPressure=%v sawHighWater=%v, want both exercised cleanly", sawPressure, sawHighWater)
	}

	// Phase 3: Advance 1s + 1ns (past PollInterval=1s, to ~17.0s, well inside the old 8s backoff!)
	// into the second spike (queue=10500 >= 10000). Because release reset backoff to 0,
	// the gate MUST read fresh immediately and defer until >19.0s instead of reusing the 16.0s 3500 depth.
	clock.Advance(time.Second + time.Nanosecond)
	secondOutcomes := runEnqueuers(t, writer, clock, workers)
	for i, o := range secondOutcomes {
		if o.err != nil {
			t.Fatalf("second-spike worker %d error = %v, want nil", i, o.err)
		}
		if o.elapsed < 2*time.Second {
			t.Fatalf("second-spike worker %d admitted after %s (<2s), missed post-release high-water spike!", i, o.elapsed)
		}
	}
	reasonsMu.Lock()
	secondDeferrals := len(reasons)
	reasonsMu.Unlock()
	if secondDeferrals < workers {
		t.Fatalf("second-spike deferrals = %d, want >= %d (every worker must defer on the second spike)", secondDeferrals, workers)
	}
	if got := inner.calls.Load(); got != 3*workers {
		t.Fatalf("total inner enqueues = %d, want %d", got, 3*workers)
	}
	// Sanity-check one single-intent call still works cleanly afterwards.
	if res, err := writer.Enqueue(context.Background(), []runtime.ReducerIntent{{Domain: reducer.DomainWorkloadIdentity}}); err != nil || res.Count != 1 {
		t.Fatalf("post-recovery Enqueue() = (%+v, %v), want Count=1, nil", res, err)
	}
}
