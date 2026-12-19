// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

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

// TestInfraReconcileRunGatedOnce proves a paused pass never calls the
// reconciler, an admitted pass runs and releases, and a probe error is a
// clean skip (#12922).
func TestInfraReconcileRunGatedOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "replay_lag"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		rec := &fakeInfraInventoryReconciler{batches: []Batch{{Ready: true}}}
		r := &Runner{Reconciler: rec, Gate: tc.gate}
		if _, err := r.runGatedOnce(context.Background()); err != nil || len(rec.calls) != 0 || tc.gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v calls=%d released=%d", tc.name, err, len(rec.calls), tc.gate.released.Load())
		}
		if len(tc.gate.loops) != 1 || tc.gate.loops[0] != "infra_inventory_reconcile" {
			t.Fatalf("%s: loops=%v", tc.name, tc.gate.loops)
		}
	}
	rec := &fakeInfraInventoryReconciler{batches: []Batch{{Ready: true}}}
	gate := &fakeMaintGate{}
	r := &Runner{Reconciler: rec, Gate: gate}
	if _, err := r.runGatedOnce(context.Background()); err != nil || len(rec.calls) != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v calls=%d released=%d", err, len(rec.calls), gate.released.Load())
	}
	rec = &fakeInfraInventoryReconciler{batches: []Batch{{Ready: true}}}
	r = &Runner{Reconciler: rec}
	if _, err := r.runGatedOnce(context.Background()); err != nil || len(rec.calls) != 1 {
		t.Fatalf("nil gate: err=%v calls=%d", err, len(rec.calls))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	if _, err := r.runGatedOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
}
