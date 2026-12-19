// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// fakeMaintGate scripts one maintgate verdict and records release calls.
// After cancelAfter acquires it cancels cancel (when set), so a Run loop
// under test always terminates even if a wait seam is bypassed.
type fakeMaintGate struct {
	reason      string
	err         error
	loops       []string
	released    atomic.Int32
	acquires    atomic.Int32
	cancelAfter int32
	cancel      context.CancelFunc
}

func (f *fakeMaintGate) Acquire(_ context.Context, loop string) (func(), string, error) {
	f.loops = append(f.loops, loop)
	if n := f.acquires.Add(1); f.cancel != nil && f.cancelAfter > 0 && n >= f.cancelAfter {
		f.cancel()
	}
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

// gateTestMaintainer builds a maintainer whose lease is always granted, so
// any lease claim or rebuild proves the cycle actually ran.
func gateTestMaintainer(gate *fakeMaintGate) (Maintainer, *fakeCollectorEvidenceRebuilder, *fakeCollectorEvidenceLeaseManager) {
	rebuilder := &fakeCollectorEvidenceRebuilder{}
	lease := &fakeCollectorEvidenceLeaseManager{claim: true}
	m := Maintainer{Rebuilder: rebuilder, LeaseManager: lease}
	if gate != nil {
		m.Gate = gate
	}
	return m, rebuilder, lease
}

// TestCollectorEvidenceRunGatedOnce proves a paused pass rebuilds nothing
// and claims no lease, an admitted pass runs and releases the gate slot,
// and a probe error is a clean skip (#12922).
func TestCollectorEvidenceRunGatedOnce(t *testing.T) {
	t.Parallel()

	if LoopCollectorEvidenceSummary != "collector_evidence_summary" {
		t.Fatalf("LoopCollectorEvidenceSummary = %q, want collector_evidence_summary", LoopCollectorEvidenceSummary)
	}
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "replay_lag"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		m, rebuilder, lease := gateTestMaintainer(tc.gate)
		rebuilt, paused, err := m.runGatedOnce(context.Background())
		if err != nil || rebuilt || !paused {
			t.Fatalf("%s: rebuilt=%v paused=%v err=%v, want false/true/nil", tc.name, rebuilt, paused, err)
		}
		if rebuilder.count() != 0 || lease.claims != 0 || lease.releases != 0 {
			t.Fatalf("%s: rebuilds=%d claims=%d releases=%d, want 0/0/0 (gate precedes lease)", tc.name, rebuilder.count(), lease.claims, lease.releases)
		}
		if tc.gate.released.Load() != 0 {
			t.Fatalf("%s: gate released %d times, want 0 (no slot was granted)", tc.name, tc.gate.released.Load())
		}
		if len(tc.gate.loops) != 1 || tc.gate.loops[0] != "collector_evidence_summary" {
			t.Fatalf("%s: loops=%v, want [collector_evidence_summary]", tc.name, tc.gate.loops)
		}
	}

	gate := &fakeMaintGate{}
	m, rebuilder, lease := gateTestMaintainer(gate)
	rebuilt, paused, err := m.runGatedOnce(context.Background())
	if err != nil || !rebuilt || paused {
		t.Fatalf("admitted: rebuilt=%v paused=%v err=%v, want true/false/nil", rebuilt, paused, err)
	}
	if rebuilder.count() != 1 || lease.claims != 1 || lease.releases != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: rebuilds=%d claims=%d releases=%d gateReleases=%d, want 1/1/1/1", rebuilder.count(), lease.claims, lease.releases, gate.released.Load())
	}
	if len(gate.loops) != 1 || gate.loops[0] != "collector_evidence_summary" {
		t.Fatalf("admitted: loops=%v, want [collector_evidence_summary]", gate.loops)
	}

	m, rebuilder, _ = gateTestMaintainer(nil)
	rebuilt, paused, err = m.runGatedOnce(context.Background())
	if err != nil || !rebuilt || paused || rebuilder.count() != 1 {
		t.Fatalf("nil gate: rebuilt=%v paused=%v err=%v rebuilds=%d, want true/false/nil/1", rebuilt, paused, err, rebuilder.count())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	rebuilt, paused, err = m.runGatedOnce(ctx)
	if rebuilt || paused || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: rebuilt=%v paused=%v err=%v, want false/false/context.Canceled", rebuilt, paused, err)
	}
}

// TestCollectorEvidenceRunGatedOncePropagatesRebuildError proves an admitted
// cycle that fails still releases the gate slot and surfaces the error, so
// Run backs off on real failures but never on gate pauses.
func TestCollectorEvidenceRunGatedOncePropagatesRebuildError(t *testing.T) {
	t.Parallel()

	boom := errors.New("rebuild boom")
	gate := &fakeMaintGate{}
	m, rebuilder, _ := gateTestMaintainer(gate)
	rebuilder.err = boom

	rebuilt, paused, err := m.runGatedOnce(context.Background())
	if rebuilt || paused || !errors.Is(err, boom) {
		t.Fatalf("rebuilt=%v paused=%v err=%v, want false/false/wrapped boom", rebuilt, paused, err)
	}
	if gate.released.Load() != 1 {
		t.Fatalf("gate released %d times, want 1 (slot freed even on cycle error)", gate.released.Load())
	}
}

// TestCollectorEvidenceRunGatePauseWaitsAndPropagatesWaitError proves Run
// waits the plain interval on a gate pause without claiming the lease or
// doubling the failure backoff, returns nil when that wait is cut short by
// cancellation, and propagates a non-cancel wait error (#12922).
func TestCollectorEvidenceRunGatePauseWaitsAndPropagatesWaitError(t *testing.T) {
	t.Parallel()

	const interval = 123 * time.Millisecond
	newPausedMaintainer := func(gate *fakeMaintGate, wait func(context.Context, time.Duration) error) (Maintainer, *fakeCollectorEvidenceRebuilder, *fakeCollectorEvidenceLeaseManager) {
		m, rebuilder, lease := gateTestMaintainer(gate)
		m.Interval = interval
		m.Wait = wait
		return m, rebuilder, lease
	}

	ctx, cancel := context.WithCancel(context.Background())
	gate := &fakeMaintGate{reason: "replay_lag", cancelAfter: 3, cancel: cancel}
	var waits []time.Duration
	m, rebuilder, lease := newPausedMaintainer(gate, func(waitCtx context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) == 1 {
			return nil
		}
		cancel()
		return waitCtx.Err()
	})
	if err := m.Run(ctx); err != nil {
		t.Fatalf("Run() on canceled pause wait = %v, want nil", err)
	}
	if len(waits) != 2 || waits[0] != interval || waits[1] != interval {
		t.Fatalf("waits=%v, want two plain-interval waits (no failure backoff on pause)", waits)
	}
	if gate.acquires.Load() != 2 || rebuilder.count() != 0 || lease.claims != 0 {
		t.Fatalf("acquires=%d rebuilds=%d claims=%d, want 2/0/0 (never claimed while paused)", gate.acquires.Load(), rebuilder.count(), lease.claims)
	}

	waitBoom := errors.New("wait boom")
	ctx2, cancel2 := context.WithCancel(context.Background())
	gate2 := &fakeMaintGate{reason: "replay_lag", cancelAfter: 3, cancel: cancel2}
	waitCalls := 0
	m2, _, _ := newPausedMaintainer(gate2, func(waitCtx context.Context, _ time.Duration) error {
		waitCalls++
		if waitCalls >= 3 {
			cancel2()
			return waitCtx.Err()
		}
		return waitBoom
	})
	if err := m2.Run(ctx2); !errors.Is(err, waitBoom) {
		t.Fatalf("Run() on pause wait error = %v, want wrapped %v", err, waitBoom)
	}
	if waitCalls != 1 {
		t.Fatalf("waitCalls=%d, want 1 (Run exits on the first non-cancel wait error)", waitCalls)
	}
}
