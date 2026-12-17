// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lines

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeRepairGate struct {
	reason   string
	err      error
	released atomic.Int32
	calls    atomic.Int32
}

func (f *fakeRepairGate) Acquire(context.Context, string) (func(), string, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

func TestRepairerGateAcquireAllBranches(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	// nil gate admits.
	r := NewRepairer(nil, nil, RepairOptions{})
	release, paused, err := r.acquireGate(context.Background())
	if err != nil || paused || release == nil {
		t.Fatalf("nil gate: paused=%v err=%v", paused, err)
	}
	release()
	for _, reason := range []string{"index_build", "replay_lag", "probe_error", "concurrency_limit"} {
		r := NewRepairer(nil, nil, RepairOptions{Gate: &fakeRepairGate{reason: reason}})
		release, paused, err := r.acquireGate(context.Background())
		if err != nil || !paused || release != nil {
			t.Fatalf("%s: paused=%v err=%v", reason, paused, err)
		}
	}
	// Probe error, live ctx.
	r = NewRepairer(nil, nil, RepairOptions{Gate: &fakeRepairGate{err: probeErr}})
	if _, paused, err := r.acquireGate(context.Background()); err != nil || !paused {
		t.Fatalf("probe: paused=%v err=%v", paused, err)
	}
	// Canceled ctx.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, paused, err := r.acquireGate(ctx); !errors.Is(err, context.Canceled) || paused {
		t.Fatalf("canceled: paused=%v err=%v", paused, err)
	}
	gate := &fakeRepairGate{}
	r = NewRepairer(nil, nil, RepairOptions{Gate: gate})
	release, paused, err = r.acquireGate(context.Background())
	if err != nil || paused || release == nil {
		t.Fatalf("admitted: paused=%v err=%v", paused, err)
	}
	release()
	if gate.released.Load() != 1 {
		t.Fatalf("released = %d", gate.released.Load())
	}
	if RepairSkippedPaused != "skipped_paused" {
		t.Fatalf("outcome = %q", RepairSkippedPaused)
	}
}

// stateRows returns one not_built state row per QueryContext call.
type stateRows struct{ done bool }

func (r *stateRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *stateRows) Scan(dest ...any) error {
	*dest[0].(*string) = StateNotBuilt
	*dest[1].(*int64) = 7
	*dest[2].(*sql.NullInt64) = sql.NullInt64{}
	return nil
}

func (r *stateRows) Err() error   { return nil }
func (r *stateRows) Close() error { return nil }

type notBuiltDatabase struct{}

func (notBuiltDatabase) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &stateRows{}, nil
}

func (notBuiltDatabase) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("no exec in gate test")
}

func (notBuiltDatabase) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("no tx in gate test")
}

type failingConner struct{ calls atomic.Int32 }

func (c *failingConner) Conn(context.Context) (*sql.Conn, error) {
	c.calls.Add(1)
	return nil, errors.New("no conn in gate test")
}

// TestRepairerTickGateOutcomes drives the gate through Tick (not just
// acquireGate) so a paused poll is proven to skip the lock and an
// admitted poll is proven to reach it and release the slot.
func TestRepairerTickGateOutcomes(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		conner := &failingConner{}
		r := NewRepairer(notBuiltDatabase{}, conner, RepairOptions{Gate: &fakeRepairGate{reason: reason}})
		outcome, err := r.Tick(context.Background())
		if err != nil || outcome != RepairSkippedPaused || conner.calls.Load() != 0 {
			t.Fatalf("%s via Tick: outcome=%q err=%v conns=%d", reason, outcome, err, conner.calls.Load())
		}
		outcome, err = r.tick(context.Background())
		if err != nil || outcome != RepairSkippedPaused {
			t.Fatalf("%s via tick: outcome=%q err=%v", reason, outcome, err)
		}
	}
	// Probe error via Tick: paused, lock untouched.
	conner := &failingConner{}
	r := NewRepairer(notBuiltDatabase{}, conner, RepairOptions{Gate: &fakeRepairGate{err: probeErr}})
	if outcome, err := r.Tick(context.Background()); err != nil || outcome != RepairSkippedPaused || conner.calls.Load() != 0 {
		t.Fatalf("probe via Tick: outcome=%q err=%v conns=%d", outcome, err, conner.calls.Load())
	}
	// Canceled ctx via Tick: cancelled outcome, nil error; via tick: failed + ctx err.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = NewRepairer(notBuiltDatabase{}, &failingConner{}, RepairOptions{Gate: &fakeRepairGate{err: probeErr}})
	if outcome, err := r.Tick(ctx); err != nil || outcome != RepairCancelled {
		t.Fatalf("canceled via Tick: outcome=%q err=%v", outcome, err)
	}
	if outcome, err := r.tick(ctx); !errors.Is(err, context.Canceled) || outcome != RepairFailed {
		t.Fatalf("canceled via tick: outcome=%q err=%v", outcome, err)
	}
	// Admitted via Tick: reaches the lock (fails), releases the slot, not paused.
	gate := &fakeRepairGate{}
	conner = &failingConner{}
	r = NewRepairer(notBuiltDatabase{}, conner, RepairOptions{Gate: gate})
	outcome, err := r.Tick(context.Background())
	if err == nil || outcome != RepairFailed || conner.calls.Load() != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted via Tick: outcome=%q err=%v conns=%d released=%d", outcome, err, conner.calls.Load(), gate.released.Load())
	}
	// nil gate via Tick also reaches the lock.
	conner = &failingConner{}
	r = NewRepairer(notBuiltDatabase{}, conner, RepairOptions{})
	if outcome, err := r.Tick(context.Background()); err == nil || outcome != RepairFailed || conner.calls.Load() != 1 {
		t.Fatalf("nil gate via Tick: outcome=%q err=%v conns=%d", outcome, err, conner.calls.Load())
	}
}
