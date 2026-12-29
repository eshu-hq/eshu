// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// FanOutReopen is what reopening one holder did. PriorFailureClass is the
// dead letter's failure class for FanOutDeadLetterReopened and
// FanOutDeadLetterSkipped, and empty for every other outcome.
type FanOutReopen struct {
	Outcome           FanOutOutcome
	PriorFailureClass string
}

// FanOutNoActiveGeneration means the holder scope has no active
// generation, so there is nothing to reopen or enqueue.
const FanOutNoActiveGeneration FanOutOutcome = "no_active_generation"

// FanOutDeadLetterSkipped means the active generation's item is a dead
// letter in an unsafe-replay class, so it stays dead and its copies stay
// pinned until an operator addresses the cause and replays it.
const FanOutDeadLetterSkipped FanOutOutcome = "dead_letter_skipped"

// FanOutDeadLetterReopened means a dead letter at the holder's active
// generation went back to pending as a full genuine pass: attempts zeroed,
// no origin stamp, owed and remaining holders kept.
const FanOutDeadLetterReopened FanOutOutcome = "dead_letter_reopened"
