// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"errors"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type retryAfterFailure interface {
	RetryAfterDelay() time.Duration
}

// maxClaimRetryDelay caps one attempt's invisibility at an hour. An
// uncapped provider Retry-After lets 10 attempts span days while looking
// busy (eshu-hq/eshu#10791); the cap bounds the worst case, winning over the
// poll-interval floor when the poll interval itself exceeds an hour
// (visibility can only move earlier, never later).
const maxClaimRetryDelay = time.Hour

// ClaimRetryDelay is the first-attempt delay ClaimedService applies before a
// retryable claim is visible again: the larger of its poll interval and the
// provider's requested delay (zero when none was requested), capped at
// maxClaimRetryDelay (which binds above one hour even when the poll interval is
// larger).
func ClaimRetryDelay(pollInterval, requested time.Duration) time.Duration {
	return ClaimRetryDelayForAttempt(pollInterval, requested, 1)
}

// ClaimRetryDelayForAttempt computes the retry visibility delay for one
// retryable claim attempt. On attempt 1 (or non-positive attempt) the floor is
// pollInterval; on subsequent attempts the floor doubles per prior attempt
// (pollInterval * 2^(attempt-1)), saturating safely at maxClaimRetryDelay
// without overflow, and yields to a larger provider-requested delay up to the
// same cap. Exponential backoff keeps multi-scope bursts (such as derived
// terraform_state or multi-repo ci_cd_run activations) from burning through
// MaxAttempts at 1-second poll intervals during transient host or upstream
// faults. Exported so components that report next_retry_at (such as the
// extension host's vulnerability source-state recorder) stay in lockstep.
func ClaimRetryDelayForAttempt(pollInterval, requested time.Duration, attempt int) time.Duration {
	backoff := max(pollInterval, 0)
	if backoff > maxClaimRetryDelay {
		backoff = maxClaimRetryDelay
	}
	for step := 1; step < attempt && backoff > 0 && backoff < maxClaimRetryDelay; step++ {
		if backoff > maxClaimRetryDelay/2 {
			backoff = maxClaimRetryDelay
			break
		}
		backoff *= 2
	}
	return min(max(backoff, requested), maxClaimRetryDelay)
}

// ClaimAttemptBudgetExhausted reports whether a retryable failure on item is
// escalated to terminal under a retry budget of maxAttempts: true once the
// work item's AttemptCount has reached a positive budget. maxAttempts <= 0
// disables the guard. ClaimedService and the extension host's source-state
// recorder (#9420) share it so a row and its claim agree on terminality.
func ClaimAttemptBudgetExhausted(maxAttempts int, item workflow.WorkItem) bool {
	return maxAttempts > 0 && item.AttemptCount >= maxAttempts
}

func (s ClaimedService) retryableVisibleAt(item workflow.WorkItem, err error) time.Time {
	var requested time.Duration
	var retryAfter retryAfterFailure
	if errors.As(err, &retryAfter) {
		requested = retryAfter.RetryAfterDelay()
	}
	return s.now().Add(ClaimRetryDelayForAttempt(s.PollInterval, requested, item.AttemptCount))
}
