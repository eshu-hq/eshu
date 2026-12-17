// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintgate

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestNewDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	def := New(Config{})
	if def.MaxConcurrent() != DefaultMaxConcurrent {
		t.Fatalf("default MaxConcurrent = %d, want %d", def.MaxConcurrent(), DefaultMaxConcurrent)
	}
	if def.MaxReplayLag() != DefaultMaxReplayLag || DefaultMaxReplayLag != time.Minute {
		t.Fatalf("default MaxReplayLag = %v (const %v), want %v", def.MaxReplayLag(), DefaultMaxReplayLag, time.Minute)
	}

	custom := New(Config{MaxConcurrent: 4, MaxReplayLag: 15 * time.Second})
	if custom.MaxConcurrent() != 4 || custom.MaxReplayLag() != 15*time.Second {
		t.Fatalf("custom = (%d, %v), want (4, 15s)", custom.MaxConcurrent(), custom.MaxReplayLag())
	}

	disabledLag := New(Config{MaxConcurrent: -1, MaxReplayLag: -1})
	if disabledLag.MaxConcurrent() != DefaultMaxConcurrent || disabledLag.MaxReplayLag() != 0 {
		t.Fatalf("disabledLag = (%d, %v), want (%d, 0)", disabledLag.MaxConcurrent(), disabledLag.MaxReplayLag(), DefaultMaxConcurrent)
	}

	var nilGate *Gate
	if nilGate.MaxConcurrent() != 0 || nilGate.MaxReplayLag() != 0 {
		t.Fatalf("nilGate = (%d, %v), want (0, 0)", nilGate.MaxConcurrent(), nilGate.MaxReplayLag())
	}
}

func TestGateAcquireAdmitsAndReleasesIdempotently(t *testing.T) {
	t.Parallel()

	probeCalls := 0
	g := New(Config{
		MaxConcurrent: 1,
		MaxReplayLag:  60 * time.Second,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			probeCalls++
			return postgres.StableKeyFillPauseState{ReplayLag: 5 * time.Second}, nil
		},
	})

	release, reason, err := g.Acquire(context.Background(), "loop_a")
	if err != nil || reason != "" || release == nil {
		t.Fatalf("first Acquire = (release=%v, reason=%q, err=%v), want admitted", release != nil, reason, err)
	}

	// Second concurrent acquire hits concurrency_limit without running the probe.
	rel2, reason2, err2 := g.Acquire(context.Background(), "loop_b")
	if err2 != nil || reason2 != PauseReasonConcurrencyLimit || rel2 != nil {
		t.Fatalf("contending Acquire = (release=%v, reason=%q, err=%v), want concurrency_limit", rel2 != nil, reason2, err2)
	}
	if probeCalls != 1 {
		t.Fatalf("probeCalls = %d, want 1 (contending loop must not hit probe)", probeCalls)
	}

	// Releasing twice is idempotent and restores the single slot cleanly.
	release()
	release()

	rel3, reason3, err3 := g.Acquire(context.Background(), "loop_b")
	if err3 != nil || reason3 != "" || rel3 == nil {
		t.Fatalf("post-release Acquire = (release=%v, reason=%q, err=%v), want admitted", rel3 != nil, reason3, err3)
	}
	rel3()
}

func TestGateAcquirePauseConditionsReleaseSlot(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg_stat_replication permission denied")
	for _, tc := range []struct {
		name         string
		state        postgres.StableKeyFillPauseState
		probeErr     error
		wantReason   string
		wantErr      error
		wantLogLevel string
	}{
		{
			name:         "index_build_pauses",
			state:        postgres.StableKeyFillPauseState{IndexBuilding: true},
			wantReason:   PauseReasonIndexBuild,
			wantLogLevel: "level=WARN",
		},
		{
			name:         "replay_lag_over_limit_pauses",
			state:        postgres.StableKeyFillPauseState{ReplayLag: 61 * time.Second},
			wantReason:   PauseReasonReplayLag,
			wantLogLevel: "level=WARN",
		},
		{
			name:         "probe_error_fails_closed",
			probeErr:     sentinel,
			wantReason:   PauseReasonProbeError,
			wantErr:      sentinel,
			wantLogLevel: "level=WARN",
		},
		{
			name:       "replay_lag_at_limit_admitted",
			state:      postgres.StableKeyFillPauseState{ReplayLag: 60 * time.Second},
			wantReason: "",
		},
		{
			name:       "unknown_disk_ignored_because_min_free_disk_zero",
			state:      postgres.StableKeyFillPauseState{DiskKnown: false, FreeDiskBytes: 0},
			wantReason: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			var returnHealthy atomic.Bool
			g := New(Config{
				MaxConcurrent: 1,
				MaxReplayLag:  60 * time.Second,
				Logger:        logger,
				Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
					if returnHealthy.Load() {
						return postgres.StableKeyFillPauseState{}, nil
					}
					return tc.state, tc.probeErr
				},
			})

			release, reason, err := g.Acquire(context.Background(), "security_alert_key_backfill")
			if reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q (err=%v)", reason, tc.wantReason, err)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want wrapping %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected err = %v", err)
			}

			if tc.wantReason == "" {
				if release == nil {
					t.Fatal("admitted acquire returned nil release")
				}
				release()
				return
			}
			if release != nil {
				t.Fatal("paused acquire must return nil release")
			}
			if tc.wantLogLevel != "" && !strings.Contains(logs.String(), tc.wantLogLevel) {
				t.Fatalf("expected log %q in %q", tc.wantLogLevel, logs.String())
			}
			if !strings.Contains(logs.String(), "reason="+tc.wantReason) {
				t.Fatalf("expected reason=%s in log %q", tc.wantReason, logs.String())
			}

			// Verify the concurrency slot was released by confirming a subsequent
			// healthy call succeeds on the 1-slot gate.
			returnHealthy.Store(true)
			rel2, reason2, err2 := g.Acquire(context.Background(), "security_alert_key_backfill")
			if err2 != nil || reason2 != "" || rel2 == nil {
				t.Fatalf("slot leaked after pause (%s): next Acquire = (release=%v, reason=%q, err=%v)",
					tc.wantReason, rel2 != nil, reason2, err2)
			}
			rel2()
		})
	}
}

func TestGateAcquireNilAndUninitializedAndCanceled(t *testing.T) {
	t.Parallel()

	// Nil gate is a safe pass-through for live contexts, and honors cancellation.
	var nilGate *Gate
	rel, reason, err := nilGate.Acquire(context.Background(), "loop")
	if err != nil || reason != "" || rel == nil {
		t.Fatalf("nil gate Acquire = (rel=%v, reason=%q, err=%v), want pass-through", rel != nil, reason, err)
	}
	rel()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if rel, reason, err := nilGate.Acquire(canceledCtx, "loop"); !errors.Is(err, context.Canceled) || reason != "" || rel != nil {
		t.Fatalf("nil gate canceled Acquire = (rel=%v, reason=%q, err=%v), want context.Canceled", rel != nil, reason, err)
	}

	// Non-nil Gate with neither Probe nor DB fails closed.
	noDB := New(Config{})
	if rel, reason, err := noDB.Acquire(context.Background(), "loop"); err == nil || reason != PauseReasonProbeError || rel != nil {
		t.Fatalf("no-DB gate Acquire = (rel=%v, reason=%q, err=%v), want probe_error", rel != nil, reason, err)
	}

	// Zero-value and partially-initialized Gates fail closed instead of panicking or admitting.
	for _, tc := range []struct {
		name string
		gate *Gate
	}{
		{name: "zero-value", gate: &Gate{}},
		{name: "slots-only", gate: &Gate{slots: make(chan struct{}, 1)}},
		{name: "probe-only", gate: &Gate{probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		}}},
	} {
		if rel, reason, err := tc.gate.Acquire(context.Background(), "loop"); err == nil || reason != PauseReasonProbeError || rel != nil {
			t.Fatalf("%s gate Acquire = (rel=%v, reason=%q, err=%v), want probe_error", tc.name, rel != nil, reason, err)
		}
	}

	// Cancellation during probe releases the slot without logging a WARN.
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	inFlightCtx, cancelInFlight := context.WithCancel(context.Background())
	g := New(Config{
		MaxConcurrent: 1,
		Logger:        logger,
		Probe: func(ctx context.Context) (postgres.StableKeyFillPauseState, error) {
			cancelInFlight()
			return postgres.StableKeyFillPauseState{}, ctx.Err()
		},
	})
	if rel, reason, err := g.Acquire(inFlightCtx, "loop"); !errors.Is(err, context.Canceled) || reason != "" || rel != nil {
		t.Fatalf("canceled-in-probe Acquire = (rel=%v, reason=%q, err=%v), want context.Canceled", rel != nil, reason, err)
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("shutdown cancel must not log WARN, got: %q", logs.String())
	}
	// Slot must be free after cancellation.
	g.probe = func(context.Context) (postgres.StableKeyFillPauseState, error) {
		return postgres.StableKeyFillPauseState{}, nil
	}
	rel, reason, err = g.Acquire(context.Background(), "loop")
	if err != nil || reason != "" || rel == nil {
		t.Fatalf("slot leaked after cancel-in-probe: (rel=%v, reason=%q, err=%v)", rel != nil, reason, err)
	}
	rel()
}

func TestGateAcquireBoundsConcurrencyUnderRace(t *testing.T) {
	t.Parallel()

	const maxConcurrent = 2
	const workers = 12
	const rounds = 20

	var logs bytes.Buffer
	var logMu sync.Mutex
	logger := slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMu, buf: &logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))

	g := New(Config{
		MaxConcurrent: maxConcurrent,
		MaxReplayLag:  60 * time.Second,
		Logger:        logger,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
	})

	var active atomic.Int32
	var maxObserved atomic.Int32
	var admitted atomic.Int64
	var paused atomic.Int64

	// Phase 1: deterministically fill all MaxConcurrent slots and hold them
	// behind a barrier while contending goroutines observe concurrency_limit.
	startBarrier := make(chan struct{})
	releaseHolders := make(chan struct{})
	var holdersWG sync.WaitGroup
	for range maxConcurrent {
		rel, reason, err := g.Acquire(context.Background(), "barrier_holder")
		if err != nil || reason != "" || rel == nil {
			t.Fatalf("barrier Acquire failed: reason=%q err=%v", reason, err)
		}
		admitted.Add(1)
		cur := active.Add(1)
		if cur > maxObserved.Load() {
			maxObserved.Store(cur)
		}
		holdersWG.Add(1)
		go func(release func()) {
			defer holdersWG.Done()
			<-releaseHolders
			active.Add(-1)
			release()
		}(rel)
	}

	var contendWG sync.WaitGroup
	for range workers - maxConcurrent {
		contendWG.Add(1)
		go func() {
			defer contendWG.Done()
			<-startBarrier
			rel, reason, err := g.Acquire(context.Background(), "barrier_contender")
			if err != nil {
				t.Errorf("unexpected barrier contender error: %v", err)
				return
			}
			if reason != PauseReasonConcurrencyLimit || rel != nil {
				t.Errorf("barrier contender got (rel=%v, reason=%q), want (nil, %q)", rel != nil, reason, PauseReasonConcurrencyLimit)
				return
			}
			paused.Add(1)
		}()
	}
	close(startBarrier)
	contendWG.Wait()
	close(releaseHolders)
	holdersWG.Wait()

	// Phase 2: concurrent acquire/release stress under -race without sleeps.
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				release, reason, err := g.Acquire(context.Background(), "race_loop")
				if err != nil {
					t.Errorf("unexpected Acquire error: %v", err)
					return
				}
				if reason == PauseReasonConcurrencyLimit {
					paused.Add(1)
					runtime.Gosched()
					continue
				}
				if reason != "" || release == nil {
					t.Errorf("unexpected Acquire result: release=%v reason=%q", release != nil, reason)
					return
				}
				admitted.Add(1)
				cur := active.Add(1)
				for {
					prev := maxObserved.Load()
					if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
						break
					}
				}
				runtime.Gosched()
				active.Add(-1)
				release()
			}
		}()
	}
	wg.Wait()

	if maxObserved.Load() > maxConcurrent {
		t.Fatalf("observed %d concurrent holders, exceeds MaxConcurrent=%d", maxObserved.Load(), maxConcurrent)
	}
	if admitted.Load() == 0 {
		t.Fatal("expected at least one admitted pass")
	}
	if paused.Load() == 0 {
		t.Fatal("expected concurrency_limit pauses under 12 contending workers")
	}
	if active.Load() != 0 {
		t.Fatalf("active holders after drain = %d, want 0", active.Load())
	}
	// All slots must be returned.
	var releases []func()
	for i := range maxConcurrent {
		rel, reason, err := g.Acquire(context.Background(), "drain_check")
		if err != nil || reason != "" || rel == nil {
			t.Fatalf("slot %d not available after drain: reason=%q err=%v", i, reason, err)
		}
		releases = append(releases, rel)
	}
	for _, rel := range releases {
		rel()
	}
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}
