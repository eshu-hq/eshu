// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// cancelAfterNErrChecks is a deterministic context whose Err() transitions to
// context.Canceled on the cancelAt-th call to Err(), proving each loop stage
// polls ctx.Err() without wall-clock flakiness.
type cancelAfterNErrChecks struct {
	context.Context
	cancelAt int64
	calls    atomic.Int64
	done     chan struct{}
}

func newCancelAfterNErrChecks(cancelAt int64) *cancelAfterNErrChecks {
	return &cancelAfterNErrChecks{
		Context:  context.Background(),
		cancelAt: cancelAt,
		done:     make(chan struct{}),
	}
}

func (c *cancelAfterNErrChecks) Err() error {
	n := c.calls.Add(1)
	if n >= c.cancelAt {
		if n == c.cancelAt {
			close(c.done)
		}
		return context.Canceled
	}
	return nil
}

func (c *cancelAfterNErrChecks) Done() <-chan struct{} {
	return c.done
}

// TestAnalyzeContextStopsPromptlyOnCancellation pins #12054 and #12145 AC 3:
// AnalyzeContext honors pre-canceled, timed-out, and mid-flight canceled
// contexts well within 1 s on a 120 MiB workload, returning ctx.Err() and no
// partial rows.
func TestAnalyzeContextStopsPromptlyOnCancellation(t *testing.T) {
	t.Parallel()

	corpus := build120MiBFixture()

	t.Run("already canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		rows, err := AnalyzeContext(ctx, corpus, Options{IncludeAmbiguous: true})
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if rows != nil {
			t.Fatalf("rows = %d, want nil on cancellation", len(rows))
		}
		if elapsed >= time.Second {
			t.Fatalf("canceled AnalyzeContext took %v, want < 1s", elapsed)
		}
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		start := time.Now()
		rows, err := AnalyzeContext(ctx, corpus, Options{IncludeAmbiguous: true})
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if rows != nil {
			t.Fatalf("rows = %d, want nil on deadline exceeded", len(rows))
		}
		if elapsed >= time.Second {
			t.Fatalf("expired AnalyzeContext took %v, want < 1s", elapsed)
		}
	})

	t.Run("mid-flight cancel on 120 MiB fixture", func(t *testing.T) {
		t.Parallel()
		// Trigger cancellation deterministically across each work loop stage
		// (artifact discovery, Ansible playbook scan, and reference indexing)
		// so we prove cancellation inside every stage rather than only at entry.
		for _, stage := range []struct {
			name     string
			cancelAt int64
		}{
			{name: "discoverArtifacts", cancelAt: 50},
			{name: "collectReachedAnsiblePlaybooks", cancelAt: 550},
			{name: "buildReferenceIndex", cancelAt: 1050},
		} {
			t.Run(stage.name, func(t *testing.T) {
				t.Parallel()
				ctx := newCancelAfterNErrChecks(stage.cancelAt)

				start := time.Now()
				rows, err := AnalyzeContext(ctx, corpus, Options{IncludeAmbiguous: true})
				elapsed := time.Since(start)
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled (checks=%d)", err, ctx.calls.Load())
				}
				if rows != nil {
					t.Fatalf("rows = %d, want nil on mid-flight cancellation", len(rows))
				}
				if elapsed >= time.Second {
					t.Fatalf("mid-flight canceled AnalyzeContext took %v, want < 1s", elapsed)
				}
				t.Logf("stage=%s cancelAt=%d checks=%d elapsed=%v", stage.name, stage.cancelAt, ctx.calls.Load(), elapsed)
			})
		}
	})
}
