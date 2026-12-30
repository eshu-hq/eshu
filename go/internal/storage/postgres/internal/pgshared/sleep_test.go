// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestJitteredRetryDelayBoundsAndUpperInclusiveSpan(t *testing.T) {
	t.Parallel()

	var gotBound int64
	got := jitteredRetryDelay(50*time.Millisecond, 150*time.Millisecond, func(n int64) int64 {
		gotBound = n
		return n - 1
	})
	wantBound := int64(100*time.Millisecond) + 1
	if gotBound != wantBound {
		t.Fatalf("int64n bound = %d, want %d", gotBound, wantBound)
	}
	if got != 150*time.Millisecond {
		t.Fatalf("jitteredRetryDelay() = %v, want 150ms", got)
	}

	called := false
	for _, tc := range []struct {
		name     string
		minDelay time.Duration
		maxDelay time.Duration
	}{
		{name: "equal_bounds", minDelay: 50 * time.Millisecond, maxDelay: 50 * time.Millisecond},
		{name: "inverted_bounds", minDelay: 150 * time.Millisecond, maxDelay: 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := jitteredRetryDelay(tc.minDelay, tc.maxDelay, func(int64) int64 {
				called = true
				return 0
			})
			if got != tc.minDelay {
				t.Fatalf("jitteredRetryDelay(%v, %v) = %v, want %v", tc.minDelay, tc.maxDelay, got, tc.minDelay)
			}
			if called {
				t.Fatal("int64n called for non-positive span")
			}
		})
	}
}

func TestCompletionWakeContentionBackoffRangeAndSpread(t *testing.T) {
	t.Parallel()

	const samples = 200
	var (
		minSeen = time.Hour
		maxSeen time.Duration
	)
	for i := 0; i < samples; i++ {
		d := CompletionWakeContentionBackoff()
		if d < 50*time.Millisecond || d > 150*time.Millisecond {
			t.Fatalf("CompletionWakeContentionBackoff() = %v, want in [50ms, 150ms]", d)
		}
		if d < minSeen {
			minSeen = d
		}
		if d > maxSeen {
			maxSeen = d
		}
	}
	if maxSeen <= 50*time.Millisecond {
		t.Fatalf("CompletionWakeContentionBackoff() max over %d samples = %v, want > 50ms", samples, maxSeen)
	}
	if minSeen >= 150*time.Millisecond {
		t.Fatalf("CompletionWakeContentionBackoff() min over %d samples = %v, want < 150ms", samples, minSeen)
	}
}

func TestWaitCompletionWakeRetryWaitsWhenActiveAndAbortsWhenCanceled(t *testing.T) {
	t.Parallel()

	start := time.Now()
	if err := WaitCompletionWakeRetry(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("WaitCompletionWakeRetry(active) error = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed < 10*time.Millisecond {
		t.Fatalf("WaitCompletionWakeRetry(10ms) returned after %v, want >= 10ms", elapsed)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitCompletionWakeRetry(canceled, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitCompletionWakeRetry(canceled) error = %v, want context.Canceled", err)
	}
}
