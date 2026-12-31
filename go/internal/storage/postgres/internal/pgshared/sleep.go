// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"math/rand/v2"
	"time"
)

const (
	// DefaultCompletionWakeLockTimeout bounds how long one wake transaction
	// waits on a contended work-item row before giving up with 55P03 and letting
	// the retry loop or queue handle it. It matches the #7597 activation
	// wake's bound.
	DefaultCompletionWakeLockTimeout = 2 * time.Second

	// CompletionWakeMaxContentionRetries bounds in-handler retries per domain
	// transaction on 55P03 (lock_timeout) or 40P01 (deadlock) before returning
	// contention to the queue (#11875-D2).
	CompletionWakeMaxContentionRetries = 2
	completionWakeRetryMinDelay        = 50 * time.Millisecond
	completionWakeRetryMaxDelay        = 150 * time.Millisecond
)

// CompletionWakeContentionBackoff returns a jittered retry delay for
// transient 55P03/40P01 lock contention.
func CompletionWakeContentionBackoff() time.Duration {
	// #nosec G404 -- jitter only spreads retry timing for transient 55P03/40P01 lock contention and makes no security decision.
	return jitteredRetryDelay(completionWakeRetryMinDelay, completionWakeRetryMaxDelay, rand.Int64N)
}

func jitteredRetryDelay(minDelay, maxDelay time.Duration, int64n func(int64) int64) time.Duration {
	span := maxDelay - minDelay
	if span <= 0 {
		return minDelay
	}
	return minDelay + time.Duration(int64n(int64(span)+1))
}

// WaitCompletionWakeRetry sleeps for delay or returns ctx.Err() if ctx is
// already canceled or expires while waiting.
func WaitCompletionWakeRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return SleepContext(ctx, delay)
}

// SleepContext waits for d or until ctx ends, returning ctx.Err() on cancel.
func SleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
