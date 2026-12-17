// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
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
	cancel   context.CancelFunc
	released atomic.Int32
}

func (f *fakeGate) Acquire(context.Context, string) (func(), string, error) {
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

type countingStore struct {
	loads  atomic.Int32
	err    error
	cancel context.CancelFunc
}

func (s *countingStore) LoadCorpusState(context.Context) (CorpusState, error) {
	s.loads.Add(1)
	if s.cancel != nil {
		s.cancel()
	}
	if s.err != nil {
		return CorpusState{}, s.err
	}
	return CorpusState{}, context.Canceled
}

func (s *countingStore) LoadShardWindow(context.Context, int, int, string, int) (WindowSnapshot, error) {
	return WindowSnapshot{}, nil
}

func (s *countingStore) RepairPartitions(context.Context, CorpusState, []Partition, []Partition) (RepairResult, error) {
	return RepairResult{}, nil
}

type fakeLease struct{}

func (fakeLease) ClaimPartitionLease(context.Context, string, int, int, string, time.Duration) (bool, error) {
	return false, nil
}

func (fakeLease) ReleasePartitionLease(context.Context, string, int, int, string) error {
	return nil
}

func TestBackstopRunGatedOnceAllBranches(t *testing.T) {
	t.Parallel()
	probeErr := errors.New("probe boom")
	sentinel := errors.New("corpus boom")
	// nil gate: RunOnce runs and its error propagates.
	store := &countingStore{err: sentinel}
	r := &Runner{Store: store, LeaseStore: fakeLease{}}
	if err := r.runGatedOnce(context.Background()); !errors.Is(err, sentinel) || store.loads.Load() != 1 {
		t.Fatalf("nil gate: err=%v loads=%d", err, store.loads.Load())
	}
	// Paused (err == nil): clean skip, store untouched, no release.
	for _, reason := range []string{"index_build", "replay_lag", "concurrency_limit"} {
		store := &countingStore{err: sentinel}
		gate := &fakeGate{reason: reason}
		r := &Runner{Store: store, LeaseStore: fakeLease{}, Gate: gate}
		if err := r.runGatedOnce(context.Background()); err != nil || store.loads.Load() != 0 || gate.released.Load() != 0 {
			t.Fatalf("%s: err=%v loads=%d released=%d", reason, err, store.loads.Load(), gate.released.Load())
		}
	}
	// Probe error, live ctx: clean skip.
	store = &countingStore{err: sentinel}
	r = &Runner{Store: store, LeaseStore: fakeLease{}, Gate: &fakeGate{err: probeErr}}
	if err := r.runGatedOnce(context.Background()); err != nil || store.loads.Load() != 0 {
		t.Fatalf("probe: err=%v loads=%d", err, store.loads.Load())
	}
	// Canceled ctx with gate error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.runGatedOnce(ctx); !errors.Is(err, context.Canceled) || store.loads.Load() != 0 {
		t.Fatalf("canceled: err=%v loads=%d", err, store.loads.Load())
	}
	// Admitted: RunOnce error propagates and release fires.
	store = &countingStore{err: sentinel}
	gate := &fakeGate{}
	r = &Runner{Store: store, LeaseStore: fakeLease{}, Gate: gate}
	if err := r.runGatedOnce(context.Background()); !errors.Is(err, sentinel) || store.loads.Load() != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v loads=%d released=%d", err, store.loads.Load(), gate.released.Load())
	}
}

func TestBackstopRunPausesOnGate(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"index_build", "replay_lag", "probe_error", "concurrency_limit"} {
		store := &countingStore{}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		r := &Runner{Store: store, LeaseStore: fakeLease{}, Gate: &fakeGate{reason: reason, cancel: cancel}, Config: Config{PollInterval: time.Millisecond}}
		_ = r.Run(ctx)
		cancel()
		if store.loads.Load() != 0 {
			t.Fatalf("%s: loads = %d, want 0 while gated", reason, store.loads.Load())
		}
	}
}

func TestBackstopRunWarningLogOnSweepError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("corpus boom")
	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	r := &Runner{Store: &countingStore{err: sentinel}, LeaseStore: fakeLease{}, Logger: logger, Config: Config{PollInterval: time.Millisecond}}
	if err := r.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(logs.String(), "relationship backstop sweep failed") {
		t.Fatalf("non-canceled sweep error must log warning:\n%s", logs.String())
	}
}

func TestBackstopRunWarningLogSuppressedWhenCanceled(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("corpus boom")
	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ctx, cancel := context.WithCancel(context.Background())
	store := &countingStore{err: sentinel, cancel: cancel}
	r := &Runner{Store: store, LeaseStore: fakeLease{}, Logger: logger, Config: Config{PollInterval: time.Millisecond}}
	if err := r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(logs.String(), "relationship backstop sweep failed") {
		t.Fatalf("canceled sweep must not log warning:\n%s", logs.String())
	}
}

func TestBackstopRunNilLoggerAndSuccessNoWarning(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("corpus boom")
	// Nil logger with a failing sweep must not panic.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	r := &Runner{Store: &countingStore{err: sentinel}, LeaseStore: fakeLease{}, Config: Config{PollInterval: time.Millisecond}}
	if err := r.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("nil logger err=%v", err)
	}
	// Successful sweeps log no warning.
	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ctx2, cancel2 := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel2()
	r2 := &Runner{Store: &fakeBackstopStore{}, LeaseStore: &fakeLeaseStore{}, Logger: logger, Config: Config{PollInterval: time.Millisecond, ShardCount: 1, Workers: 1}}
	if err := r2.Run(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("success err=%v", err)
	}
	if strings.Contains(logs.String(), "relationship backstop sweep failed") {
		t.Fatalf("successful sweep must not log warning:\n%s", logs.String())
	}
}
