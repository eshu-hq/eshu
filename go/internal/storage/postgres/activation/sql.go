// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

// insertObligationQuery is the one-row idempotent write ProjectorQueue.Ack
// runs inside its transaction, after the generation is activated and before
// commit. A first activation inserts a pending row. A re-activation of a
// generation whose row is obsolete (it was retired while its scope pointer
// was NULL after a failed re-projection, and the #7116 failed-scope
// refinalize re-activated it) owes it again. completed stays
// terminal: the refinalize spares the cross_repo_evidence phase, so a
// completed generation still has its phase. inapplicable stays terminal: the
// generation's facts are unchanged.
//
// Lock order: Ack already holds the scope row (updateProjectorScopeGenerationQuery)
// when this statement locks the conflicting obligation row, which ON
// CONFLICT DO UPDATE does even when its WHERE skips the update. Finalize and
// RetireInapplicable take the same scope-then-obligation order, Claim and
// Prune skip locked rows, and catch-up holds no scope lock, so this adds no
// wait cycle.
const insertObligationQuery = `
INSERT INTO activation_obligations (scope_id, generation_id, work_item_id)
VALUES ($1, $2, $3)
ON CONFLICT (scope_id, generation_id) DO UPDATE
SET state = 'pending', finished_at = NULL, lease_owner = NULL, lease_until = NULL,
    created_at = clock_timestamp(), work_item_id = EXCLUDED.work_item_id
WHERE activation_obligations.state = 'obsolete'
`

// claimObligationQuery leases the next open obligation. Fresh pending rows
// claim ahead of expired leased retries, and expired retries rotate in
// lease_until order (round-robin fairness) so a failing, held, or slow
// obligation cannot head-of-line starve newly activated repository scopes. It
// locks only the obligation row, skips rows another claimer holds, and repeats
// the row-self claimability predicate in the UPDATE so the EvalPlanQual
// recheck drops a row another claimer leased and committed between snapshot
// and lock. The lease and the clock are the database clock (clock_timestamp()),
// never the caller's. claim_token increases on every claim, so it fences every
// earlier owner, including the same owner name after a restart.
const claimObligationQuery = `
WITH eligible AS (
    SELECT scope_id, generation_id
    FROM activation_obligations AS obligation
    WHERE state = 'pending' OR (state = 'leased' AND lease_until <= clock_timestamp())
    ORDER BY (state = 'leased'), COALESCE(lease_until, created_at), created_at, scope_id, generation_id
    LIMIT 1
    FOR NO KEY UPDATE OF obligation SKIP LOCKED
)
UPDATE activation_obligations AS obligation
SET state = 'leased', lease_owner = $1,
    lease_until = clock_timestamp() + ($2::double precision * interval '1 millisecond'),
    claim_token = claim_token + 1
FROM eligible
WHERE obligation.scope_id = eligible.scope_id
  AND obligation.generation_id = eligible.generation_id
  AND (obligation.state = 'pending'
       OR (obligation.state = 'leased' AND obligation.lease_until <= clock_timestamp()))
RETURNING obligation.scope_id, obligation.generation_id, obligation.lease_owner,
    obligation.claim_token, obligation.lease_until, obligation.created_at
`

// finalizeLockTimeoutQuery bounds every lock wait inside Finalize. A scope
// row held by a long ingestion commit or Ack makes Finalize fail fast and
// retry on a later pass instead of piling up behind it.
const finalizeLockTimeoutQuery = `SELECT set_config('lock_timeout', '1s', true)`

// lockScopeQuery is Finalize's first lock. Ack, Fail and the ingestion
// commit all take the scope row before any generation, work or obligation
// row, so Finalize does the same and cannot join a wait cycle with them.
const lockScopeQuery = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1
FOR NO KEY UPDATE
`

// lockObligationQuery is Finalize's second lock, taken after the scope row.
const lockObligationQuery = `
SELECT claim_token, COALESCE(lease_owner, ''), state,
    COALESCE(lease_until > clock_timestamp(), FALSE)
FROM activation_obligations
WHERE scope_id = $1 AND generation_id = $2
FOR NO KEY UPDATE
`

// obsoleteObligationQuery retires an obligation whose scope moved to another
// generation. It is token- and lease-fenced like completion.
const obsoleteObligationQuery = `
UPDATE activation_obligations
SET state = 'obsolete', lease_owner = NULL, lease_until = NULL,
    finished_at = clock_timestamp()
WHERE scope_id = $1 AND generation_id = $2 AND state = 'leased'
  AND claim_token = $3 AND lease_owner = $4 AND lease_until > clock_timestamp()
`

// inapplicableObligationQuery retires an obligation whose generation can
// never carry a backward-evidence phase. It is token- and lease-fenced like
// completion. Prune never deletes an inapplicable row (only the generation
// cascade does), so CatchUp, which skips any generation that already has a
// row, cannot owe it again.
const inapplicableObligationQuery = `
UPDATE activation_obligations
SET state = 'inapplicable', lease_owner = NULL, lease_until = NULL,
    finished_at = clock_timestamp()
WHERE scope_id = $1 AND generation_id = $2 AND state = 'leased'
  AND claim_token = $3 AND lease_owner = $4 AND lease_until > clock_timestamp()
`

// repositoryFactQuery reports whether the exact generation carries a
// repository fact. Deferred maintenance publishes a backward-evidence phase
// only for partitions that own a repository (activeRepositoryGenerationsQuery
// reads fact_kind = 'repository' without a tombstone filter, and so does
// this), so a generation without one can never get a phase. It is an index
// seek on fact_records (scope_id, generation_id, fact_kind, observed_at DESC).
const repositoryFactQuery = `
SELECT EXISTS (
    SELECT 1 FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND fact_kind = 'repository'
)
`

// phaseReadyQuery checks the exact generation's own backward-evidence phase.
// Every key column is pinned to the obligation's generation, so a phase that
// another generation of the same scope published never satisfies it.
const phaseReadyQuery = `
SELECT EXISTS (
    SELECT 1 FROM graph_projection_phase_state
    WHERE scope_id = $1 AND acceptance_unit_id = $1
      AND source_run_id = $2 AND generation_id = $2
      AND keyspace = 'cross_repo_evidence'
      AND phase = 'backward_evidence_committed'
)
`

// wakeQuery wakes up to WakeBatchLimit deployment_mapping rows of the exact
// scope generation once backward evidence commits (or the obligation retires
// inapplicable):
//   - future-deferred retrying rows in cross_repo_backward_evidence_not_ready
//     keep their visibility-only wake (status, attempts, failure fields stay
//     unchanged);
//   - stale-retrying rows (cross_repo_backward_evidence_stale) and dead_letter
//     rows in either backward-evidence class reopen cleanly to pending with
//     attempt_count = 0, cleared failure fields, the replay flag consumed
//     (that run IS the owed rerun, #11159), and reopened_at stamped so
//     rows that exceeded BackwardEvidenceMaxWait during a slow Phase 1
//     automatically self-heal once backward evidence commits (#12876).
//
// It skips rows another transaction holds and repeats the row-self predicates
// in the UPDATE for the EvalPlanQual recheck.
const wakeQuery = `
WITH eligible AS (
    SELECT work_item_id FROM fact_work_items AS work
    WHERE scope_id = $1 AND generation_id = $2 AND stage = 'reducer'
      AND domain = 'deployment_mapping'
      AND failure_class IN (
          'cross_repo_backward_evidence_not_ready',
          'cross_repo_backward_evidence_stale'
      )
      AND lease_owner IS NULL AND claim_until IS NULL
      AND ((status = 'retrying'
            AND (visible_at > clock_timestamp()
                 OR failure_class = 'cross_repo_backward_evidence_stale'))
           OR status = 'dead_letter')
    ORDER BY work_item_id
    LIMIT 32
    FOR NO KEY UPDATE OF work SKIP LOCKED
)
UPDATE fact_work_items AS work
SET status = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN 'pending'
        ELSE work.status
    END,
    attempt_count = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN 0
        ELSE work.attempt_count
    END,
    replay_attempt_baseline = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN 0
        ELSE work.replay_attempt_baseline
    END,
    failure_class = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN NULL
        ELSE work.failure_class
    END,
    failure_message = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN NULL
        ELSE work.failure_message
    END,
    failure_details = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN NULL
        ELSE work.failure_details
    END,
    cross_scope_replay_required = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN FALSE
        ELSE work.cross_scope_replay_required
    END,
    reopened_at = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN clock_timestamp()
        ELSE work.reopened_at
    END,
    last_requeue_reason = CASE
        WHEN work.status = 'dead_letter'
          OR work.failure_class = 'cross_repo_backward_evidence_stale'
        THEN 'producer_activation_settle'
        ELSE work.last_requeue_reason
    END,
    visible_at = clock_timestamp(),
    next_attempt_at = clock_timestamp(),
    updated_at = clock_timestamp()
FROM eligible
WHERE work.work_item_id = eligible.work_item_id
  AND work.lease_owner IS NULL AND work.claim_until IS NULL
  AND work.failure_class IN (
      'cross_repo_backward_evidence_not_ready',
      'cross_repo_backward_evidence_stale'
  )
  AND ((work.status = 'retrying'
        AND (work.visible_at > clock_timestamp()
             OR work.failure_class = 'cross_repo_backward_evidence_stale'))
       OR work.status = 'dead_letter')
`

// remainingWorkQuery reports whether the generation still has a
// deployment_mapping handler in flight (it may have read readiness before the
// phase committed and fail later) or a waiting/stale/dead-lettered
// backward-evidence row the wake did not reach. Either keeps the obligation
// open (#12876).
const remainingWorkQuery = `
SELECT EXISTS (
    SELECT 1 FROM fact_work_items
    WHERE scope_id = $1 AND generation_id = $2 AND stage = 'reducer'
      AND domain = 'deployment_mapping'
      AND (status IN ('claimed', 'running')
           OR (lease_owner IS NULL AND claim_until IS NULL
               AND failure_class IN (
                   'cross_repo_backward_evidence_not_ready',
                   'cross_repo_backward_evidence_stale'
               )
               AND ((status = 'retrying'
                     AND (visible_at > clock_timestamp()
                          OR failure_class = 'cross_repo_backward_evidence_stale'))
                    OR status = 'dead_letter')))
)
`

// requeueWorkPendingQuery shortens a work_pending obligation's lease to
// WorkPendingRetryDelay from the database clock, in the same transaction
// as the wake it just committed (#12581). The row stays leased to the
// caller -- so a same-lease Finalize still works and the lease check
// constraint holds -- but expires at poll cadence instead of after the
// full claim lease, and Claim then treats it as an ordinary expired
// leased retry. LEAST keeps the write a pure shortening: a claim made
// with a lease shorter than the delay keeps its own expiry. It is
// token- and lease-fenced like completion.
const requeueWorkPendingQuery = `
UPDATE activation_obligations
SET lease_until = LEAST(lease_until,
    clock_timestamp() + ($5::double precision * interval '1 millisecond'))
WHERE scope_id = $1 AND generation_id = $2 AND state = 'leased'
  AND claim_token = $3 AND lease_owner = $4 AND lease_until > clock_timestamp()
`

// stillOwnedQuery rechecks the lease on the database clock before a partial
// wake commits, so a wake never commits under an expired lease.
const stillOwnedQuery = `
SELECT EXISTS (
    SELECT 1 FROM activation_obligations
    WHERE scope_id = $1 AND generation_id = $2 AND state = 'leased'
      AND claim_token = $3 AND lease_owner = $4 AND lease_until > clock_timestamp()
)
`

// inapplicableQuery reports whether the exact scope generation's activation
// obligation has terminally retired as inapplicable (no repository fact or
// repo_id collision loser), certifying that no maintenance pass will ever
// publish its backward_evidence_committed phase. Primary key is
// (generation_id, scope_id), so this is a single PK index seek.
const inapplicableQuery = `
SELECT EXISTS (
    SELECT 1 FROM activation_obligations
    WHERE scope_id = $1 AND generation_id = $2
      AND state = 'inapplicable'
)
`

// completeObligationQuery is the token-fenced completion.
const completeObligationQuery = `
UPDATE activation_obligations
SET state = 'completed', finished_at = clock_timestamp(),
    lease_owner = NULL, lease_until = NULL
WHERE scope_id = $1 AND generation_id = $2 AND state = 'leased'
  AND claim_token = $3 AND lease_owner = $4 AND lease_until > clock_timestamp()
`
