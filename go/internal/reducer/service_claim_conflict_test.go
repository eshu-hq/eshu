// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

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
	mu        sync.Mutex
	conflicts int
	calls     int
	intents   []reducercontract.Intent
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
		return reducercontract.Intent{}, false, nil
	}
	next := s.intents[0]
	s.intents = s.intents[1:]
	return next, true, nil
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
	return reducercontract.Result{Status: ResultStatusSucceeded}, nil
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
		Domain:       DomainDeploymentMapping,
		Status:       IntentStatusClaimed,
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
				source  WorkSource
				sink    WorkSink
				drained func() bool
			)
			if tc.batch {
				bs := &conflictingBatchSource{conflictingSingleSource: conflictingSingleSource{
					conflicts: 3,
					intents:   intents,
				}}
				source = bs
				sink = &fakeBatchWorkSink{}
				drained = bs.drained
			} else {
				ss := &conflictingSingleSource{
					conflicts: 2 * tc.workers,
					intents:   intents,
				}
				source = ss
				sink = &singleOnlyWorkSink{}
				drained = ss.drained
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			svc := Service{
				Workers:            tc.workers,
				BatchPrefetchDepth: tc.prefetchDepth,
				WorkSource:         source,
				Executor:           exec,
				WorkSink:           sink,
				Logger:             logger,
				PollInterval:       time.Millisecond,
				Wait: func(ctx context.Context, _ time.Duration) error {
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
