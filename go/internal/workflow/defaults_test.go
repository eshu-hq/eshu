// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import "testing"

// TestDefaultClaimMaxAttemptsMatchesExpiredLeaseCap pins the one-budget
// mental model across all three enforcers (eshu-hq/eshu#10472): the collector
// runner (ClaimedService.MaxAttempts), the FailClaimRetryable store guard,
// and the expired-lease reaper all escalate once AttemptCount reaches this
// value. A drift between the claim budget and the reap budget would
// dead-letter identical attempts differently depending on which path ran.
func TestDefaultClaimMaxAttemptsMatchesExpiredLeaseCap(t *testing.T) {
	t.Parallel()

	if got, want := DefaultClaimMaxAttempts(), DefaultExpiredLeaseMaxRequeues(); got != want {
		t.Fatalf("DefaultClaimMaxAttempts() = %d, want DefaultExpiredLeaseMaxRequeues() = %d", got, want)
	}
}

// TestAttemptBudgetExhaustedClassPinsValue pins the store-side dead-letter
// class FailClaimRetryable writes when the attempt budget runs out
// (eshu-hq/eshu#10472). It is the same wire value the collector runner
// writes through FailClaimTerminal, so both escalations read identically on
// the status surface (already registered in commonFailureClasses).
func TestAttemptBudgetExhaustedClassPinsValue(t *testing.T) {
	t.Parallel()

	if got, want := FailureClassAttemptBudgetExhausted, "attempt_budget_exhausted"; got != want {
		t.Fatalf("FailureClassAttemptBudgetExhausted = %q, want %q", got, want)
	}
}
