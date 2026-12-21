// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queuestore

// ReplayRetryAllowanceAssignments is the SET-list fragment of the five
// writers that move a dead-lettered or failed fact_work_items row back to
// pending while keeping attempt_count: the three operator replay paths (the
// admin replay store, the recovery replay and its bounded drain variant,
// #11182), the reducer's poison-liveness auto-retry sweep
// (poison.RecoverDeadLettersQuery, #11217), and the activation wake
// re-enqueue (activationWakeSetClause, #11184). Each carrier pairs it with an
// attempt_count assignment that raises its stage's row to at least 1, so a
// dead letter at attempt 0 gets baseline 1 and its first claim counts 1. It
// gives a replayed or recovered row the retry allowance of a new row without
// lowering attempt_count, which stays the monotonic claim fence (every
// projector worker shares one lease owner, so a lowered attempt_count would
// let a stale holder of an old claim match a new claim at the same attempt).
// No writer lowers an attempt_count (#11185): the reconcile re-open and the
// refinalize re-enqueue keep it too and write the same baseline and refund
// resets inline, because they apply them only to some rows (a finished row,
// an existing row) and do not carry this fragment.
//
// replay_attempt_baseline takes the row's attempt_count at the replay (at
// least 1, matching the attempt_count raise each carrier writes).
// ProjectorQueue.Fail subtracts it from the projection budget and
// ReducerQueue.Fail subtracts it from the retry budget (#11184), so a
// replayed row gets the same retries a new row gets.
// admission_wait_attempts goes back to 0, so the admission budget starts fresh,
// and source_paced_waits (#10882) goes back to 0 with it: the projection count
// subtracts the paced waits as well as the baseline, so a replayed row that kept
// them would count attempt_count - 0 - paced - attempt_count, a negative number
// that grants extra projection retries. Only a projector row ever holds a
// non-zero value there, so the reset is unconditional.
// cross_scope_replay_required goes back to FALSE: every carrier moves a
// terminal row to pending, and that run IS the owed rerun, so a flag a
// #11159 unsafe fail preserved is consumed here instead of firing again on
// the replayed row's next ACK (#11159 replay-consumption audit).
//
// The right-hand sides read the row version before the UPDATE, so the
// fragment is the same whether it runs before or after the attempt_count
// assignment. Column references are unqualified so the fragment fits the
// aliased admin UPDATE (fact_work_items AS work), the unaliased recovery
// UPDATE and the aliased sweep UPDATE (fact_work_items AS target); no
// carrier's FROM list exposes a column with these names (the sweep has no
// FROM list: its CTEs are read only inside subqueries).
// The fragment has no trailing comma: writers append it as the last
// assignment of the SET list, after reopened_at, so the literal that opens the
// SET list still names reopened_at for the #9320 source guard
// (TestEveryTerminalReopenWriterStampsReopenedAt).
const ReplayRetryAllowanceAssignments = `cross_scope_replay_required = FALSE,
        replay_attempt_baseline = CASE
            WHEN stage IN ('projector', 'reducer') THEN GREATEST(attempt_count, 1)
            ELSE replay_attempt_baseline
        END,
        admission_wait_attempts = 0,
        source_paced_waits = 0`
