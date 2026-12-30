// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// wakeAckWaitsAfterCommit re-runs the Ack's wakes after its transaction
// committed (#11228). The park side of a wait writes first and reads second:
// failIntent commits the wait row, then re-checks the provider in a new
// statement. The in-tx wakes read before the Ack commits, so a waiter that
// parks inside the Ack's open window is seen by neither side. Reading again
// after the commit closes that window: under read committed each statement
// sees every transaction committed before it starts, so if the park's
// re-check missed the activation (the Ack committed after the re-check
// started), the wait row committed before that re-check and therefore
// before this re-wake starts.
//
// It re-runs the terminal-generation probe too, because the Ack's
// maintenance supersedes older generations in the same window. It runs on
// the pool connection, never on the committed transaction, detached from the
// caller's cancellation and bounded by reducerqueue.AckPostCommitWakeTimeout. The wakes
// are idempotent: a woken wait row is deleted, so a re-wake of a row the
// in-tx wake or the park re-check already reopened is a no-op. A failure or
// timeout is logged at ERROR and metered (outcome=error), never returned:
// the generation is already active, and the audit plus the 10-minute
// backstop still bound the miss. The reopened rows are stamped with the
// re-wake's own clock read, not the Ack's pre-transaction one: visible_at
// and reopened_at move to the wake time, as for the in-tx wake.
func (q ProjectorQueue) wakeAckWaitsAfterCommit(ctx context.Context, work projector.ScopeGenerationWork) {
	if q.SkipAckPostCommitWake {
		return
	}
	q.wakeAckWaitsAfterCommitWithin(ctx, work, reducerqueue.AckPostCommitWakeTimeout)
}

// wakeAckWaitsAfterCommitWithin is wakeAckWaitsAfterCommit with an explicit
// bound, so the timeout path is testable without a five-second wait.
func (q ProjectorQueue) wakeAckWaitsAfterCommitWithin(
	ctx context.Context,
	work projector.ScopeGenerationWork,
	timeout time.Duration,
) {
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	now := q.now()
	site := telemetry.WaitingWakeSiteAckPostCommit
	if err := reducerqueue.WakeTerminalGenerationActiveWaits(wakeCtx, q.database, q.Instruments, site, now); err != nil {
		reducerqueue.LogPostCommitWakeError(context.WithoutCancel(ctx), "ack", work.Scope.ScopeID, "", err)
	}
	if err := reducerqueue.WakeAckActivationWaits(wakeCtx, q.database, q.Instruments, site, work, now); err != nil {
		reducerqueue.LogPostCommitWakeError(context.WithoutCancel(ctx), "ack", work.Scope.ScopeID, work.Generation.GenerationID, err)
	}
}
