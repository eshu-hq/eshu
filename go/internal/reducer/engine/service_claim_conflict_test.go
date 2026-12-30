// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type conflictingSingleSource struct {
	mu          sync.Mutex
	conflicts   int
	calls       int
	emptyClaims int
	intents     []reducercontract.Intent
}

func (s *conflictingSingleSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls <= s.conflicts {
		return reducercontract.Intent{}, false, fmt.Errorf("claim reducer work: %w: deadlock detected (SQLSTATE 40P01)",
			failure.ErrWorkClaimConflict)
	}
	if len(s.intents) == 0 {
		s.emptyClaims++
		return reducercontract.Intent{}, false, nil
	}
	next := s.intents[0]
	s.intents = s.intents[1:]
	return next, true, nil
}

func (s *conflictingSingleSource) emptyCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.emptyClaims
}

func (s *conflictingSingleSource) drained() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls > s.conflicts && len(s.intents) == 0
}

type conflictingBatchSource struct {
	conflictingSingleSource
}

func (s *conflictingBatchSource) ClaimBatch(_ context.Context, limit int) ([]reducercontract.Intent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls <= s.conflicts {
		return nil, fmt.Errorf("batch claim reducer work: %w: deadlock detected (SQLSTATE 40P01)",
			failure.ErrWorkClaimConflict)
	}
	if len(s.intents) == 0 {
		s.emptyClaims++
		return nil, nil
	}
	end := limit
	if end > len(s.intents) {
		end = len(s.intents)
	}
	batch := append([]reducercontract.Intent(nil), s.intents[:end]...)
	s.intents = s.intents[end:]
	return batch, nil
}

type noopClaimConflictExecutor struct {
	mu       sync.Mutex
	executed int
}

func (e *noopClaimConflictExecutor) Execute(context.Context, reducercontract.Intent) (reducercontract.Result, error) {
	e.mu.Lock()
	e.executed++
	e.mu.Unlock()
	return reducercontract.Result{Status: reducercontract.ResultStatusSucceeded}, nil
}

func (e *noopClaimConflictExecutor) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.executed
}

type singleOnlyWorkSink struct {
	mu    sync.Mutex
	acked int
}

func (s *singleOnlyWorkSink) Ack(context.Context, reducercontract.Intent, reducercontract.Result) error {
	s.mu.Lock()
	s.acked++
	s.mu.Unlock()
	return nil
}

func (s *singleOnlyWorkSink) Fail(context.Context, reducercontract.Intent, error) error { return nil }

func claimConflictTestIntent(id string) reducercontract.Intent {
	now := time.Now().UTC()
	return reducercontract.Intent{
		IntentID:     id,
		ScopeID:      "scope-12143",
		GenerationID: "gen-12143",
		SourceSystem: "git",
		Domain:       reducercontract.DomainDeploymentMapping,
		Status:       reducercontract.IntentStatusClaimed,
		EnqueuedAt:   now,
		AvailableAt:  now,
	}
}

func TestServiceRunKeepsWorkersAfterClaimConflict(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		workers       int
		prefetchDepth int
		batch         bool
		wantMode      string
	}{
		{name: "sequential", workers: 1, batch: false, wantMode: "mode=single"},
		{name: "per_item_concurrent", workers: 4, batch: false, wantMode: "mode=single"},
		{name: "batch_concurrent", workers: 4, prefetchDepth: 0, batch: true, wantMode: "mode=batch"},
		{name: "batch_prefetch", workers: 4, prefetchDepth: 8, batch: true, wantMode: "mode=batch"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &noopClaimConflictExecutor{}
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))
			intents := []reducercontract.Intent{
				claimConflictTestIntent("intent-1"),
				claimConflictTestIntent("intent-2"),
			}

			var (
				source        WorkSource
				sink          WorkSink
				drained       func() bool
				emptyCount    func() int
				wantConflicts int
			)
			if tc.batch {
				bs := &conflictingBatchSource{conflictingSingleSource: conflictingSingleSource{
					conflicts: 3,
					intents:   intents,
				}}
				source = bs
				sink = &fakeBatchWorkSink{}
				drained = bs.drained
				emptyCount = bs.emptyCount
				wantConflicts = bs.conflicts
			} else {
				ss := &conflictingSingleSource{
					conflicts: 2 * tc.workers,
					intents:   intents,
				}
				source = ss
				sink = &singleOnlyWorkSink{}
				drained = ss.drained
				emptyCount = ss.emptyCount
				wantConflicts = ss.conflicts
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			const pollInterval = 37 * time.Millisecond
			var (
				waitMu       sync.Mutex
				totalWaits   int
				badDurations []time.Duration
			)
			svc := Service{
				Workers:            tc.workers,
				BatchPrefetchDepth: tc.prefetchDepth,
				WorkSource:         source,
				Executor:           exec,
				WorkSink:           sink,
				Logger:             logger,
				PollInterval:       pollInterval,
				Wait: func(ctx context.Context, d time.Duration) error {
					waitMu.Lock()
					totalWaits++
					if d != pollInterval {
						badDurations = append(badDurations, d)
					}
					waitMu.Unlock()
					if drained() && exec.count() >= len(intents) {
						cancel()
						return context.Canceled
					}
					return ctx.Err()
				},
			}

			if err := svc.Run(ctx); err != nil {
				t.Fatalf("Run() error = %v, want nil: transient ErrWorkClaimConflict must not stop reducer", err)
			}
			if !drained() {
				t.Fatal("claim loop stopped before scripted conflicts and intents drained")
			}
			waitMu.Lock()
			gotTotalWaits := totalWaits
			gotBadDurations := append([]time.Duration(nil), badDurations...)
			waitMu.Unlock()
			if len(gotBadDurations) > 0 {
				t.Fatalf("Wait() received non-PollInterval durations %v, want %v", gotBadDurations, pollInterval)
			}
			// Wait() is invoked only on empty polls and on recoverClaimConflict.
			// Subtracting observed empty polls pins the exact conflict-backoff waits.
			gotConflictWaits := gotTotalWaits - emptyCount()
			if gotConflictWaits < wantConflicts {
				t.Fatalf("conflict-backoff Wait() calls = %d (total=%d empty=%d), want >= %d", gotConflictWaits, gotTotalWaits, emptyCount(), wantConflicts)
			}
			if got, want := exec.count(), len(intents); got != want {
				t.Fatalf("executed intents = %d, want %d", got, want)
			}
			logs := logBuf.String()
			for _, want := range []string{"queue=reducer", tc.wantMode, "failure_class=reducer_claim_conflict"} {
				if !strings.Contains(logs, want) {
					t.Fatalf("logs missing %q:\n%s", want, logs)
				}
			}
		})
	}
}

type fatalClaimSource struct{ err error }

func (s fatalClaimSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	return reducercontract.Intent{}, false, s.err
}

type fatalBatchClaimSource struct{ err error }

func (s fatalBatchClaimSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	return reducercontract.Intent{}, false, s.err
}

func (s fatalBatchClaimSource) ClaimBatch(context.Context, int) ([]reducercontract.Intent, error) {
	return nil, s.err
}

func TestServiceRunStillStopsOnNonConflictClaimError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("relation fact_work_items does not exist")
	cases := []struct {
		name          string
		workers       int
		prefetchDepth int
		batch         bool
	}{
		{name: "sequential", workers: 1, batch: false},
		{name: "per_item_concurrent", workers: 2, batch: false},
		{name: "batch_concurrent", workers: 2, prefetchDepth: 0, batch: true},
		{name: "batch_prefetch", workers: 2, prefetchDepth: 4, batch: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var source WorkSource = fatalClaimSource{err: wantErr}
			var sink WorkSink = &singleOnlyWorkSink{}
			if tc.batch {
				source = fatalBatchClaimSource{err: wantErr}
				sink = &fakeBatchWorkSink{}
			}
			svc := Service{
				Workers:            tc.workers,
				BatchPrefetchDepth: tc.prefetchDepth,
				WorkSource:         source,
				Executor:           &noopClaimConflictExecutor{},
				WorkSink:           sink,
				Wait:               func(context.Context, time.Duration) error { return nil },
			}
			err := svc.Run(context.Background())
			if !errors.Is(err, wantErr) {
				t.Fatalf("Run() error = %v, want %v", err, wantErr)
			}
		})
	}
}

type blockingThenConflictBatchSource struct {
	mu      sync.Mutex
	calls   int
	intents []reducercontract.Intent
}

func (s *blockingThenConflictBatchSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	return reducercontract.Intent{}, false, nil
}

func (s *blockingThenConflictBatchSource) ClaimBatch(_ context.Context, limit int) ([]reducercontract.Intent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		end := limit
		if end > len(s.intents) {
			end = len(s.intents)
		}
		batch := append([]reducercontract.Intent(nil), s.intents[:end]...)
		s.intents = s.intents[end:]
		return batch, nil
	}
	return nil, fmt.Errorf("batch claim reducer work: %w: deadlock detected (SQLSTATE 40P01)",
		failure.ErrWorkClaimConflict)
}

type gatedClaimConflictExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *gatedClaimConflictExecutor) Execute(ctx context.Context, _ reducercontract.Intent) (reducercontract.Result, error) {
	select {
	case e.started <- struct{}{}:
	default:
	}
	select {
	case <-e.release:
	case <-ctx.Done():
		return reducercontract.Result{}, ctx.Err()
	}
	return reducercontract.Result{Status: reducercontract.ResultStatusSucceeded}, nil
}

func TestServiceBatchPrefetchCancelsDuringClaimConflictWaitWithBufferedItems(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	exec := &gatedClaimConflictExecutor{
		started: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	source := &blockingThenConflictBatchSource{
		intents: []reducercontract.Intent{
			claimConflictTestIntent("buffered-1"),
			claimConflictTestIntent("buffered-2"),
			claimConflictTestIntent("buffered-3"),
			claimConflictTestIntent("buffered-4"),
			claimConflictTestIntent("buffered-5"),
		},
	}
	waitEntered := make(chan struct{}, 1)
	svc := Service{
		Workers:            2,
		BatchPrefetchDepth: 4,
		WorkSource:         source,
		Executor:           exec,
		WorkSink:           &fakeBatchWorkSink{},
		PollInterval:       25 * time.Millisecond,
		Wait: func(waitCtx context.Context, _ time.Duration) error {
			select {
			case waitEntered <- struct{}{}:
			default:
			}
			<-waitCtx.Done()
			return waitCtx.Err()
		},
	}

	done := make(chan error, 1)
	go func() { done <- svc.Run(ctx) }()

	select {
	case <-exec.started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for first buffered item to start executing")
	}
	select {
	case <-waitEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for claimPrefetchBatches to enter recoverClaimConflict Wait")
	}
	cancel()
	close(exec.release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil on clean cancel during recoverClaimConflict wait", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for batch_prefetch service to exit after cancel during recoverClaimConflict wait")
	}
}
