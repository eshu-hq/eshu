// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeGate struct {
	reason   string
	err      error
	cancel   context.CancelFunc
	calls    atomic.Int32
	released atomic.Int32
}

func (f *fakeGate) Acquire(context.Context, string) (func(), string, error) {
	f.calls.Add(1)
	if f.cancel != nil {
		defer f.cancel()
	}
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

func TestAcquireGateAllBranches(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	// nil gate admits with a callable release.
	release, paused, err := acquireGate(context.Background(), nil, "infra_resource_entity_backfill")
	if err != nil || paused || release == nil {
		t.Fatalf("nil gate: paused=%v err=%v release nil=%v", paused, err, release == nil)
	}
	release()
	// Paused (err == nil).
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		gate := &fakeGate{reason: reason}
		rel, p, e := acquireGate(context.Background(), gate, "x")
		if e != nil || !p || rel != nil || gate.released.Load() != 0 {
			t.Fatalf("%s: paused=%v err=%v rel nil=%v released=%d", reason, p, e, rel == nil, gate.released.Load())
		}
	}
	// Probe error, live ctx: paused.
	rel, p, e := acquireGate(context.Background(), &fakeGate{err: probeErr}, "x")
	if e != nil || !p || rel != nil {
		t.Fatalf("probe: paused=%v err=%v", p, e)
	}
	// Canceled ctx with gate error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rel, p, e = acquireGate(ctx, &fakeGate{err: probeErr}, "x")
	if !errors.Is(e, context.Canceled) || p || rel != nil {
		t.Fatalf("canceled: paused=%v err=%v", p, e)
	}
	// Admitted: release callable and records.
	gate := &fakeGate{}
	rel, p, e = acquireGate(context.Background(), gate, "x")
	if e != nil || p || rel == nil {
		t.Fatalf("admitted: paused=%v err=%v", p, e)
	}
	rel()
	if gate.released.Load() != 1 {
		t.Fatalf("released=%d", gate.released.Load())
	}
}

func TestRunBackgroundPausesOnGate(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"index_build", "replay_lag", "probe_error", "concurrency_limit"} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		gate := &fakeGate{reason: reason, cancel: cancel}
		err := RunBackground(ctx, nil, BackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
		cancel()
		if err == nil {
			t.Fatalf("%s: err = nil, want ctx error without touching DB", reason)
		}
		if gate.calls.Load() != 1 {
			t.Fatalf("%s: calls = %d", reason, gate.calls.Load())
		}
	}
}

func TestRunBackgroundAdmittedErrorReleasesGate(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	gate := &fakeGate{}
	err := RunBackground(ctx, nil, BackgroundOptions{Gate: gate, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond})
	if err == nil {
		t.Fatal("want ctx error after admitted failing attempts")
	}
	if gate.released.Load() == 0 || gate.released.Load() != gate.calls.Load() {
		t.Fatalf("released=%d calls=%d, want equal and >0", gate.released.Load(), gate.calls.Load())
	}
}
