// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orphan

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// fakeMaintGate scripts one maintgate verdict and records release calls.
type fakeMaintGate struct {
	reason   string
	err      error
	loops    []string
	released atomic.Int32
}

func (f *fakeMaintGate) Acquire(_ context.Context, loop string) (func(), string, error) {
	f.loops = append(f.loops, loop)
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

// TestGraphOrphanRunGatedOnce proves a paused pass never sweeps or claims,
// an admitted pass runs and releases, and a probe error is a clean skip
// (#12922).
func TestGraphOrphanRunGatedOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "index_build"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		sweeper := &fakeGraphOrphanSweeper{results: []Result{{}}}
		lease := &fakeGraphOrphanLeaseManager{claimResults: []bool{true}}
		r := &Runner{Sweeper: sweeper, LeaseManager: lease, Config: Config{LeaseOwner: "o"}, Gate: tc.gate}
		if _, err := r.runGatedOnce(context.Background()); err != nil || sweeper.callCount() != 0 || lease.claimCalls != 0 || tc.gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v sweeps=%d claims=%d released=%d", tc.name, err, sweeper.callCount(), lease.claimCalls, tc.gate.released.Load())
		}
		if len(tc.gate.loops) != 1 || tc.gate.loops[0] != "graph_orphan_sweep" {
			t.Fatalf("%s: loops=%v", tc.name, tc.gate.loops)
		}
	}
	sweeper := &fakeGraphOrphanSweeper{results: []Result{{}}}
	gate := &fakeMaintGate{}
	r := &Runner{Sweeper: sweeper, Gate: gate}
	if _, err := r.runGatedOnce(context.Background()); err != nil || sweeper.callCount() != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v sweeps=%d released=%d", err, sweeper.callCount(), gate.released.Load())
	}
	sweeper = &fakeGraphOrphanSweeper{results: []Result{{}}}
	r = &Runner{Sweeper: sweeper}
	if _, err := r.runGatedOnce(context.Background()); err != nil || sweeper.callCount() != 1 {
		t.Fatalf("nil gate: err=%v sweeps=%d", err, sweeper.callCount())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	if _, err := r.runGatedOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
}
