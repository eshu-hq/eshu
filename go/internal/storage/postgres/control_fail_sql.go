// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// This file holds the claim-failure mutation statements: FailClaimRetryable
// requeues the work item behind a visibility horizon, FailClaimTerminal parks
// it. Both write the claim and item rows atomically under one candidate lock,
// and both stamp the bounded failure taxonomy (class, message, operation,
// status code, terminal flag) onto the claim row and the work item's
// last_failure_* columns together.

// failRetryableFallbackClass stamps a retryable failure that arrived with a
// blank failure class (eshu-hq/eshu#10472). "retryable" is the shared SDK
// provider class, already registered in commonFailureClasses, so the status
// surface reads a fallback row as-is with no leaf change.
const failRetryableFallbackClass = "retryable"

// failRetryableFallbackMessage stamps a retryable failure that arrived with
// a blank failure message. It is bounded and carries no scopes, claim IDs,
// URLs, or secrets.
const failRetryableFallbackMessage = "retryable claim failure recorded without caller telemetry"

// failWorkflowClaimRetryableQuery fails one active claim epoch retryable and
// requeues its work item, with three store-side guards (eshu-hq/eshu#10472):
//
//   - Blank caller telemetry falls back to bounded non-empty values: the
//     requeue leg coalesces the blank-tolerant $7/$8 caller values onto the
//     $14/$15 fallbacks instead of NULL, so an external caller that omits
//     FailureClass/FailureMessage no longer leaves empty failure telemetry
//     behind. Non-empty caller values pass through untouched.
//   - A caller VisibleAt at or before ObservedAt yields to an atomic
//     SQL-side exponential backoff floor from the locked attempt count
//     (min(1s * 2^(attempt-1), 1h)), so a zero VisibleAt parks the item 1s
//     out instead of requeueing it immediately visible at 64 claims/sec. A
//     strictly future caller VisibleAt ($2 > $1) is honored unchanged,
//     including sub-second horizons.
//   - The candidate splits on the bound attempt budget ($12): below the
//     budget the item requeues to pending, at or past it the claim and the
//     item dead-letter atomically to failed_terminal with $13 and
//     failure_terminal, matching the ClaimedService and ReapExpiredClaims
//     boundary (attempt_count >= maxAttempts escalates).
//
// The claim legs stay split CTEs, but the work item row is written exactly
// once, by the final UPDATE with CASE branches: a CTE-plus-main double
// write of the same row reports rows-affected 0 (the main UPDATE skips its
// own statement's tuple), which would fake every success as a fenced-away
// epoch to the rows-affected classifier. The EXISTS gate on updated_claim
// keeps the pre-guard shape: the item moves only when the claim moved.
const failWorkflowClaimRetryableQuery = `
WITH candidate AS (
    SELECT item.work_item_id, item.attempt_count AS work_attempt_count
    FROM workflow_work_items AS item
    JOIN workflow_claims AS claim
      ON claim.claim_id = $5
     AND claim.work_item_id = item.work_item_id
    WHERE item.work_item_id = $6
      AND item.current_claim_id = $5
      AND item.current_fencing_token = $3
      AND item.current_owner_id = $4
      AND item.status = 'claimed'
      AND claim.fencing_token = $3
      AND claim.owner_id = $4
      AND claim.status = 'active'
    FOR UPDATE OF item, claim
),
requeue_candidate AS (
    SELECT * FROM candidate WHERE work_attempt_count < $12
),
deadletter_candidate AS (
    SELECT * FROM candidate WHERE work_attempt_count >= $12
),
updated_claim_requeue AS (
    UPDATE workflow_claims AS claim
    SET status = 'failed_retryable',
        finished_at = $1,
        failure_class = COALESCE(NULLIF(BTRIM($7), ''), $14),
        failure_message = COALESCE(NULLIF(BTRIM($8), ''), $15),
        failure_operation = NULLIF($9, ''),
        failure_status_code = NULLIF($10, 0),
        failure_terminal = $11,
        updated_at = $1
    FROM requeue_candidate
    WHERE claim.claim_id = $5
      AND claim.work_item_id = requeue_candidate.work_item_id
    RETURNING claim.claim_id
),
updated_claim_deadletter AS (
    UPDATE workflow_claims AS claim
    SET status = 'failed_terminal',
        finished_at = $1,
        failure_class = $13,
        failure_message = COALESCE(NULLIF(BTRIM($8), ''), 'retryable claim failures exhausted retry budget ' || $12::text || ' at attempt ' || deadletter_candidate.work_attempt_count::text),
        failure_operation = NULLIF($9, ''),
        failure_status_code = NULLIF($10, 0),
        failure_terminal = TRUE,
        updated_at = $1
    FROM deadletter_candidate
    WHERE claim.claim_id = $5
      AND claim.work_item_id = deadletter_candidate.work_item_id
    RETURNING claim.claim_id
),
updated_claim AS (
    SELECT * FROM updated_claim_requeue
    UNION ALL
    SELECT * FROM updated_claim_deadletter
)
UPDATE workflow_work_items AS item
SET status = CASE WHEN candidate.work_attempt_count >= $12 THEN 'failed_terminal' ELSE 'pending' END,
    current_claim_id = NULL,
    current_owner_id = NULL,
    lease_expires_at = NULL,
    visible_at = CASE WHEN candidate.work_attempt_count >= $12 THEN item.visible_at WHEN $2 > $1 THEN $2 ELSE $1 + make_interval(secs => LEAST(3600, 1 << LEAST(GREATEST(candidate.work_attempt_count, 1) - 1, 30))) END,
    updated_at = $1,
    last_failure_class = CASE WHEN candidate.work_attempt_count >= $12 THEN $13 ELSE COALESCE(NULLIF(BTRIM($7), ''), $14) END,
    last_failure_message = CASE WHEN candidate.work_attempt_count >= $12 THEN COALESCE(NULLIF(BTRIM($8), ''), 'retryable claim failures exhausted retry budget ' || $12::text || ' at attempt ' || candidate.work_attempt_count::text) ELSE COALESCE(NULLIF(BTRIM($8), ''), $15) END,
    last_failure_operation = NULLIF($9, ''),
    last_failure_status_code = NULLIF($10, 0),
    last_failure_terminal = CASE WHEN candidate.work_attempt_count >= $12 THEN TRUE ELSE $11 END
FROM candidate
WHERE item.work_item_id = candidate.work_item_id
  AND EXISTS (SELECT 1 FROM updated_claim)
`

const failWorkflowClaimTerminalQuery = `
WITH candidate AS (
    SELECT item.work_item_id
    FROM workflow_work_items AS item
    JOIN workflow_claims AS claim
      ON claim.claim_id = $4
     AND claim.work_item_id = item.work_item_id
    WHERE item.work_item_id = $5
      AND item.current_claim_id = $4
      AND item.current_fencing_token = $2
      AND item.current_owner_id = $3
      AND item.status = 'claimed'
      AND claim.fencing_token = $2
      AND claim.owner_id = $3
      AND claim.status = 'active'
    FOR UPDATE OF item, claim
),
updated_claim AS (
    UPDATE workflow_claims AS claim
    SET status = 'failed_terminal',
        finished_at = $1,
        failure_class = NULLIF($6, ''),
        failure_message = NULLIF($7, ''),
        failure_operation = NULLIF($8, ''),
        failure_status_code = NULLIF($9, 0),
        failure_terminal = $10,
        updated_at = $1
    FROM candidate
    WHERE claim.claim_id = $4
      AND claim.work_item_id = candidate.work_item_id
    RETURNING claim.claim_id
)
UPDATE workflow_work_items AS item
SET status = 'failed_terminal',
    current_claim_id = NULL,
    current_owner_id = NULL,
    lease_expires_at = NULL,
    updated_at = $1,
    last_failure_class = NULLIF($6, ''),
    last_failure_message = NULLIF($7, ''),
    last_failure_operation = NULLIF($8, ''),
    last_failure_status_code = NULLIF($9, 0),
    last_failure_terminal = $10
FROM candidate
WHERE item.work_item_id = candidate.work_item_id
  AND EXISTS (SELECT 1 FROM updated_claim)
`
