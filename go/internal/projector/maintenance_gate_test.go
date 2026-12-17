// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakeGate struct {
	reason   string
	err      error
	released atomic.Int32
	calls    atomic.Int32
}

func (f *fakeGate) Acquire(context.Context, string) (func(), string, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

func TestRunGatedPassAllBranches(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("pass boom")
	probeErr := errors.New("probe boom")
	var ran atomic.Int32
	fn := func() error { ran.Add(1); return nil }
	if err := runGatedPass(context.Background(), nil, "search_document_sweeper", fn); err != nil || ran.Load() != 1 {
		t.Fatalf("nil gate: err=%v ran=%d", err, ran.Load())
	}
	if err := runGatedPass(context.Background(), nil, "x", func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("nil gate fn err = %v", err)
	}
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		ran.Store(0)
		gate := &fakeGate{reason: reason}
		if err := runGatedPass(context.Background(), gate, "x", fn); err != nil || ran.Load() != 0 || gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v ran=%d released=%d", reason, err, ran.Load(), gate.released.Load())
		}
	}
	ran.Store(0)
	gate := &fakeGate{err: probeErr}
	if err := runGatedPass(context.Background(), gate, "x", fn); err != nil || ran.Load() != 0 || gate.released.Load() != 0 {
		t.Fatalf("probe error: err=%v ran=%d", err, ran.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runGatedPass(ctx, &fakeGate{err: probeErr}, "x", fn); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
	gate = &fakeGate{}
	if err := runGatedPass(context.Background(), gate, "x", func() error { return sentinel }); !errors.Is(err, sentinel) || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v released=%d", err, gate.released.Load())
	}
	ran.Store(0)
	gate = &fakeGate{}
	if err := runGatedPass(context.Background(), gate, "x", fn); err != nil || ran.Load() != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted ok: err=%v ran=%d released=%d", err, ran.Load(), gate.released.Load())
	}
}

func TestSearchSweeperRunPausesOnGate(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"index_build", "replay_lag", "probe_error", "concurrency_limit"} {
		gate := &fakeGate{reason: reason}
		s := SearchDocumentProjectionSweeper{Gate: gate, Interval: time.Millisecond, Wait: func(context.Context, time.Duration) error { return context.Canceled }}
		if err := s.Run(context.Background()); err == nil {
			t.Fatalf("%s: want canceled from Wait", reason)
		}
		if gate.calls.Load() != 1 {
			t.Fatalf("%s: gate calls = %d", reason, gate.calls.Load())
		}
	}
}

func TestConfigDriftSweeperRunReleasesGateSlot(t *testing.T) {
	t.Parallel()
	gate := &fakeGate{}
	s := ConfigStateDriftCatchUpSweeper{Gate: gate, Interval: time.Millisecond, Wait: func(context.Context, time.Duration) error { return context.Canceled }}
	if err := s.Run(context.Background()); err == nil {
		t.Fatal("want canceled")
	}
	if gate.released.Load() != 1 {
		t.Fatalf("released = %d, want 1", gate.released.Load())
	}
}

func TestSweeperRunErrorLoggingBranches(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("list boom")
	waitCanceled := func(context.Context, time.Duration) error { return context.Canceled }

	// Search sweeper: RunOnce error with live ctx logs; success does not;
	// canceled ctx returns ctx.Err without logging.
	var logs bytes.Buffer
	s := SearchDocumentProjectionSweeper{Pending: &fakePendingLister{err: sentinel}, Intents: &fakeSweepIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := s.Run(context.Background()); !errors.Is(err, context.Canceled) || !strings.Contains(logs.String(), "eshu search document projection sweep failed") {
		t.Fatalf("search error: err=%v logs=%s", err, logs.String())
	}
	logs.Reset()
	s = SearchDocumentProjectionSweeper{Pending: &fakePendingLister{}, Intents: &fakeSweepIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := s.Run(context.Background()); !errors.Is(err, context.Canceled) || strings.Contains(logs.String(), "sweep failed") {
		t.Fatalf("search success: err=%v logs=%s", err, logs.String())
	}
	logs.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s = SearchDocumentProjectionSweeper{Pending: &fakePendingLister{err: sentinel}, Intents: &fakeSweepIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := s.Run(ctx); !errors.Is(err, context.Canceled) || strings.Contains(logs.String(), "sweep failed") {
		t.Fatalf("search canceled: err=%v logs=%s", err, logs.String())
	}
	// Drift sweeper: same three branches.
	logs.Reset()
	d := ConfigStateDriftCatchUpSweeper{Active: &fakeActiveStateSnapshotScopeLister{err: sentinel}, Intents: &fakeCatchUpIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := d.Run(context.Background()); !errors.Is(err, context.Canceled) || !strings.Contains(logs.String(), "config state drift catch-up sweep failed") {
		t.Fatalf("drift error: err=%v logs=%s", err, logs.String())
	}
	logs.Reset()
	d = ConfigStateDriftCatchUpSweeper{Active: &fakeActiveStateSnapshotScopeLister{}, Intents: &fakeCatchUpIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := d.Run(context.Background()); !errors.Is(err, context.Canceled) || strings.Contains(logs.String(), "sweep failed") {
		t.Fatalf("drift success: err=%v logs=%s", err, logs.String())
	}
	logs.Reset()
	d = ConfigStateDriftCatchUpSweeper{Active: &fakeActiveStateSnapshotScopeLister{err: sentinel}, Intents: &fakeCatchUpIntentWriter{}, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Wait: waitCanceled}
	if err := d.Run(ctx); !errors.Is(err, context.Canceled) || strings.Contains(logs.String(), "sweep failed") {
		t.Fatalf("drift canceled: err=%v logs=%s", err, logs.String())
	}
}
