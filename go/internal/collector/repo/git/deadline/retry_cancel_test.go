// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadline

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestRunRetryingCancelledContextReturnsRawError pins the shutdown passthrough:
// when the parent context is already cancelled, the attempt's error returns
// unwrapped — a shutdown is not a command failure, so it must never be
// classified into a *Failure.
func TestRunRetryingCancelledContextReturnsRawError(t *testing.T) {
	t.Parallel()

	h := newRetryHarness(t, fastLimits)
	ctx, cancel := context.WithCancel(h.ctx)
	cancel()

	run := &scripted{outcome: []string{"ok"}}
	err := RunRetrying(ctx, fastLimits, h.command(run, Fetch))
	if err == nil {
		t.Fatal("RunRetrying(cancelled ctx) = nil, want the cancelled command error")
	}
	var failure *Failure
	if errors.As(err, &failure) {
		t.Fatalf("RunRetrying(cancelled ctx) = %v (%T), want the raw error, not a classified *Failure", err, err)
	}
}

// TestRunRetryingInterruptedSleepReturnsRawError pins the backoff-interrupt
// passthrough: when the retry backoff itself is interrupted, the pending
// attempt's error returns unwrapped rather than as a *Failure, matching the
// cancelled-context path above.
func TestRunRetryingInterruptedSleepReturnsRawError(t *testing.T) {
	t.Parallel()

	h := newRetryHarness(t, fastLimits)
	sleepErr := errors.New("backoff interrupted by shutdown")
	run := &scripted{outcome: []string{dnsStderr}}
	cmd := h.command(run, Fetch)
	cmd.Sleep = func(context.Context, time.Duration) error { return sleepErr }

	err := RunRetrying(h.ctx, fastLimits, cmd)
	if err == nil {
		t.Fatal("RunRetrying(interrupted sleep) = nil, want the pending attempt error")
	}
	var failure *Failure
	if errors.As(err, &failure) {
		t.Fatalf("RunRetrying(interrupted sleep) = %v (%T), want the raw error, not a classified *Failure", err, err)
	}
	if run.callCount() != 1 {
		t.Fatalf("attempts = %d, want exactly the one attempt before the interrupted backoff", run.callCount())
	}
}
