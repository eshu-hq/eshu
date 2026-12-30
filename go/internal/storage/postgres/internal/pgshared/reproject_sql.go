// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"

// ReprojectReopenedCTE re-opens the target generation's canonical projector
// row. The store re-open (hint-fenced) and the skipped-parse re-open
// (identity-fenced, ReprojectActiveGeneration) share it, so both apply the same
// in-flight guard and retry-budget reset.
const ReprojectReopenedCTE = `reopened AS (
    INSERT INTO fact_work_items (
        work_item_id, scope_id, generation_id, stage, domain, status,
        attempt_count, admission_wait_attempts, source_paced_waits, lease_owner, claim_until,
        visible_at, last_attempt_at, next_attempt_at, failure_class,
        failure_message, failure_details, payload, created_at, updated_at
    )
    SELECT
        'projector_' || $2 || '_' || target.generation_id, $2, target.generation_id,
        'projector', 'source_local', 'pending', 0, 0, 0, NULL, NULL, $1, NULL, NULL,
        NULL, NULL, NULL, jsonb_build_object('reconcile_reopen_count', 1), $1, $1
    FROM target
    ON CONFLICT (work_item_id) DO UPDATE
    SET status = 'pending',
        -- #11185: never lowered; a finished row only rises to at least 1.
        attempt_count = CASE
            WHEN fact_work_items.status IN ('succeeded', 'failed', 'dead_letter')
            THEN GREATEST(fact_work_items.attempt_count, 1)
            ELSE fact_work_items.attempt_count
        END,
        -- #10671: the admission counter mirrors the attempt fence exactly:
        -- a terminal reopen starts both budgets fresh, a live re-open keeps
        -- both, so the refund AttemptCount-AdmissionWaitAttempts can never
        -- go negative and a spent budget never silently revives.
        admission_wait_attempts = CASE
            WHEN fact_work_items.status IN ('succeeded', 'failed', 'dead_letter') THEN 0
            ELSE fact_work_items.admission_wait_attempts
        END,
        source_paced_waits = CASE
            WHEN fact_work_items.status IN ('succeeded', 'failed', 'dead_letter') THEN 0
            ELSE fact_work_items.source_paced_waits
        END,
        -- #11182, #11185: a finished row's baseline takes the kept count, so
        -- attempt_count - admission_wait_attempts - source_paced_waits -
        -- replay_attempt_baseline starts at 0 and the next claim counts 1.
        replay_attempt_baseline = CASE
            WHEN fact_work_items.status IN ('succeeded', 'failed', 'dead_letter')
            THEN GREATEST(fact_work_items.attempt_count, 1)
            ELSE fact_work_items.replay_attempt_baseline
        END,
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = EXCLUDED.visible_at,
        next_attempt_at = NULL,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        payload = jsonb_set(
            COALESCE(fact_work_items.payload, '{}'::jsonb),
            '{reconcile_reopen_count}',
            to_jsonb(COALESCE((fact_work_items.payload ->> 'reconcile_reopen_count')::int, 0) + 1)
        ),
        updated_at = EXCLUDED.updated_at,
        reopened_at = ` + queuestore.ReopenedAtUpsertValue + `
    WHERE NOT (
        fact_work_items.status IN ('pending', 'retrying')
        OR (
            fact_work_items.status IN ('claimed', 'running')
            AND fact_work_items.claim_until > $1
        )
    )
    RETURNING generation_id
)
`
