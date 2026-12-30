// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// claimProjectorWorkPoolSQL is the pool half of the projector claim
// statement: the candidate pool, the fenced lock step, the claim, the fence
// bump, the post-claim sibling reclaim, and the result SELECT. It
// concatenates byte for byte after claimProjectorWorkSweepSQL; the split is
// a file-length cut at a CTE boundary, keep it there.
const claimProjectorWorkPoolSQL = `-- Hoist the statement snapshot's waiting (pending/retrying) and ready
-- (pending/retrying/expired-lease) projector work rows joined to
-- scope_generations once (#11941 Pivot #1b), so the #7469 marked hold floor,
-- #7473 full hold floor, and per-scope oldest-ready selection share one index
-- scan instead of re-probing fact_work_items and scope_generations per row.
-- Zero row locks are taken here; all seven SKIP LOCKED clauses stay unchanged.
projector_pool_work AS MATERIALIZED (
    SELECT same.work_item_id,
           same.scope_id,
           same.generation_id,
           same.status,
           same.updated_at,
           (
               (same.visible_at IS NULL OR same.visible_at <= $1)
               AND (same.claim_until IS NULL OR same.claim_until <= $1)
           ) AS is_ready,
           CASE
             WHEN same.status IN ('claimed', 'running') AND same.claim_until <= $1 THEN 0
             ELSE 1
           END AS reclaim_rank,
           held_generation.ingested_at AS generation_ingested_at,
           held_generation.status AS generation_status,
           held_generation.is_delta AS generation_is_delta,
           (held_generation.projection_write_started_at IS NOT NULL) AS generation_is_marked
    FROM fact_work_items AS same
    JOIN scope_generations AS held_generation
      ON held_generation.generation_id = same.generation_id
    WHERE same.stage = 'projector'
      AND same.status IN ('pending', 'retrying', 'claimed', 'running')
      AND (
          same.status IN ('pending', 'retrying')
          OR (
              (same.visible_at IS NULL OR same.visible_at <= $1)
              AND (same.claim_until IS NULL OR same.claim_until <= $1)
          )
      )
),
-- #7469: minimum (ingested_at, generation_id) per scope among waiting
-- (pending/retrying) marked generations in the snapshot and generations spared
-- at lock time by marker_spared. Because strict tuple comparison '<' over
-- non-null (ingested_at, generation_id) is irreflexive and totally ordered, a
-- generation is held by some older marked generation iff it is strictly newer
-- than the per-scope minimum. Terminal rows never hold: a dead-lettered marked
-- generation heals through the graph_dirty full snapshot.
projector_marked_hold_floor AS MATERIALIZED (
    SELECT DISTINCT ON (scope_id)
           scope_id,
           ingested_at,
           generation_id
    FROM (
        SELECT waiting.scope_id,
               waiting.generation_ingested_at AS ingested_at,
               waiting.generation_id
        FROM projector_pool_work AS waiting
        WHERE waiting.status IN ('pending', 'retrying')
          AND waiting.generation_status IN ('pending', 'failed')
          AND waiting.generation_is_marked
        UNION ALL
        SELECT spared.scope_id,
               spared.ingested_at,
               spared.generation_id
        FROM locked_stale_scope_generations AS spared
        WHERE spared.marker_spared
    ) AS marked_holders
    ORDER BY scope_id, ingested_at ASC, generation_id ASC
),
-- #7473: minimum (ingested_at, generation_id) per scope among waiting
-- (pending/retrying) full generations. Applied only to delta rows below: a
-- newer full supersedes an older full instead of waiting behind it, and
-- terminal fulls never hold.
projector_full_hold_floor AS MATERIALIZED (
    SELECT DISTINCT ON (waiting.scope_id)
           waiting.scope_id,
           waiting.generation_ingested_at AS ingested_at,
           waiting.generation_id
    FROM projector_pool_work AS waiting
    WHERE waiting.status IN ('pending', 'retrying')
      AND waiting.generation_status IN ('pending', 'failed')
      AND NOT waiting.generation_is_delta
    ORDER BY waiting.scope_id, waiting.generation_ingested_at ASC, waiting.generation_id ASC
),
-- Every concurrent projector claimer for a scope must target the same oldest
-- ready unheld row. This CTE excludes ONLY rows superseded in this statement
-- (superseded_stale_projector_generations) plus held rows BEFORE DISTINCT ON
-- (scope_id). Filtering supersedable_projector_generations happens AFTER
-- DISTINCT ON in candidate_pool so a scope whose older supersedable row was
-- skipped by SKIP LOCKED yields no claim instead of promoting a newer row.
oldest_ready_projector_work AS MATERIALIZED (
    SELECT DISTINCT ON (same.scope_id)
           same.work_item_id,
           same.scope_id,
           same.updated_at,
           same.reclaim_rank
    FROM projector_pool_work AS same
    LEFT JOIN projector_marked_hold_floor AS marked_hold
      ON marked_hold.scope_id = same.scope_id
    LEFT JOIN projector_full_hold_floor AS full_hold
      ON full_hold.scope_id = same.scope_id
    WHERE same.is_ready
      AND NOT EXISTS (
          SELECT 1
          FROM superseded_stale_projector_generations AS superseded_same
          WHERE superseded_same.work_item_id = same.work_item_id
      )
      AND (
          marked_hold.generation_id IS NULL
          OR NOT (
              (marked_hold.ingested_at, marked_hold.generation_id) <
              (same.generation_ingested_at, same.generation_id)
          )
      )
      AND (
          NOT same.generation_is_delta
          OR full_hold.generation_id IS NULL
          OR NOT (
              (full_hold.ingested_at, full_hold.generation_id) <
              (same.generation_ingested_at, same.generation_id)
          )
      )
    ORDER BY same.scope_id, same.reclaim_rank, same.updated_at ASC, same.work_item_id ASC
),
-- candidate_pool is the snapshot view of claimable rows, with each row's
-- snapshot fence. EvalPlanQual in the lock step re-reads only the locked work
-- and fence rows; pool columns keep their snapshot values either way.
-- MATERIALIZED is a plan choice, not a correctness one: it keeps the pool
-- evaluated once and stops the planner from inlining it into one join tree.
candidate_pool AS MATERIALIZED (
    SELECT work.work_item_id,
           work.scope_id,
           scoped_fence.fence AS snapshot_fence,
           work.updated_at,
           work.reclaim_rank,
           -- Every candidate row satisfies (claim_until IS NULL OR claim_until <= $1),
           -- which is strictly disjoint from live_projector_leases (claim_until > $1),
           -- so no candidate can count itself in projector_source_inflight.
           COALESCE(source_inflight.inflight_count, 0) AS projector_source_inflight_count,
           0 AS projector_source_fair_rank
    FROM oldest_ready_projector_work AS work
    JOIN ingestion_scopes AS candidate_scope
      ON candidate_scope.scope_id = work.scope_id
    JOIN projector_scope_claim_fences AS scoped_fence
      ON scoped_fence.scope_id = work.scope_id
    LEFT JOIN projector_source_inflight AS source_inflight
      ON source_inflight.source_system = candidate_scope.source_system
    WHERE (
          $4 = ''
          OR candidate_scope.source_system = $4
      )
      AND NOT EXISTS (
          SELECT 1
          FROM supersedable_projector_generations AS supersedable
          WHERE supersedable.work_item_id = work.work_item_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM live_projector_leases AS inflight
          WHERE inflight.scope_id = work.scope_id
            AND inflight.work_item_id <> work.work_item_id
      )
),
-- The lock step visits pool rows in claim order and locks the work row, then
-- its scope's fence row, both SKIP LOCKED; LockRows takes them in locking
-- clause order. It repeats the work row's row-self predicates so EvalPlanQual
-- drops a row claimed after the snapshot (#7108), and joins on fence equality
-- so it drops a scope another claimer claimed in after the snapshot (#7115).
-- A busy work row leaves the fence row unlocked. The pool is sorted in a
-- subquery on the claim-order keys so the planner sees those pathkeys, drops
-- the top-level Sort, and nested-loops the work and fence probes in order:
-- LIMIT 1 then stops at the first lockable row instead of probing every pool
-- row. A CTE scan exposes no order, so ORDER BY inside candidate_pool would
-- not do this. The outer ORDER BY stays and keeps the order guaranteed.
candidate AS (
    SELECT work.work_item_id
    FROM (
        SELECT *
        FROM candidate_pool
        ORDER BY
          reclaim_rank,
          projector_source_inflight_count ASC,
          projector_source_fair_rank ASC,
          updated_at ASC,
          work_item_id ASC
    ) AS pool
    JOIN fact_work_items AS work
      ON work.work_item_id = pool.work_item_id
    JOIN projector_scope_claim_fences AS claim_fence
      ON claim_fence.scope_id = pool.scope_id
     AND claim_fence.fence = pool.snapshot_fence
    WHERE work.stage = 'projector'
      AND work.status IN ('pending', 'retrying', 'claimed', 'running')
      AND (work.visible_at IS NULL OR work.visible_at <= $1)
      AND (work.claim_until IS NULL OR work.claim_until <= $1)
    ORDER BY
      pool.reclaim_rank,
      pool.projector_source_inflight_count ASC,
      pool.projector_source_fair_rank ASC,
      pool.updated_at ASC,
      pool.work_item_id ASC
    LIMIT 1
    FOR UPDATE OF work SKIP LOCKED
    FOR NO KEY UPDATE OF claim_fence SKIP LOCKED
),
claimed AS (
    UPDATE fact_work_items AS work
    SET status = 'claimed',
        attempt_count = work.attempt_count + 1,
        lease_owner = $2,
        claim_until = $3,
        last_attempt_at = $1,
        updated_at = $1
    FROM candidate
    WHERE work.work_item_id = candidate.work_item_id
    RETURNING work.work_item_id, work.scope_id, work.generation_id, work.attempt_count, work.admission_wait_attempts, work.source_paced_waits, work.replay_attempt_baseline
),
-- Bump the fence of the scope this statement claimed in. Data-modifying CTEs
-- always run to completion, so this runs although nothing reads it. It updates
-- only the fence row the lock step already holds, so it never waits.
claimed_scope_fence AS (
    UPDATE projector_scope_claim_fences AS fenced_scope
    SET fence = fenced_scope.fence + 1
    FROM claimed
    WHERE fenced_scope.scope_id = claimed.scope_id
),
locked_claim_siblings AS (
    SELECT stale.work_item_id,
           claimed.work_item_id AS claimed_work_item_id
    FROM fact_work_items AS stale
    JOIN claimed
      ON stale.scope_id = claimed.scope_id
    WHERE stale.stage = 'projector'
      AND stale.work_item_id <> claimed.work_item_id
      AND stale.status IN ('claimed', 'running')
      AND stale.claim_until <= $1
    ORDER BY stale.work_item_id
    FOR NO KEY UPDATE OF stale SKIP LOCKED
),
reclaimed_claim_siblings AS (
    UPDATE fact_work_items AS stale
    SET status = 'retrying',
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = $1,
        next_attempt_at = $1,
        updated_at = $1,
        failure_class = 'projector_stale_scope_reclaim',
        failure_message = 'expired duplicate projector lease reclaimed',
        failure_details = CASE
            WHEN stale.failure_class = 'projector_stale_scope_reclaim' THEN stale.failure_details
            ELSE (jsonb_build_object(
                'scope_id', stale.scope_id,
                'work_item_id', stale.work_item_id,
                'claimed_work_item_id', locked.claimed_work_item_id
            ) || ` + pgshared.PriorFailureStaleSQL + `)::text
        END
    FROM locked_claim_siblings AS locked
    WHERE stale.work_item_id = locked.work_item_id
      AND stale.stage = 'projector'
      AND stale.status IN ('claimed', 'running')
      AND stale.claim_until <= $1
)
SELECT
    scope.scope_id,
    scope.source_system,
    scope.scope_kind,
    COALESCE(scope.parent_scope_id, ''),
    COALESCE(scope.active_generation_id, ''),
    -- An already-activated generation is never a first generation: its
    -- re-projection (#7978 reconcile, #7209 zombie heal) must retract what
    -- the graph holds beyond it, even on a scope with no other generation.
    generation.activated_at IS NOT NULL OR EXISTS (
        SELECT 1
        FROM scope_generations AS prior_generation
        WHERE prior_generation.scope_id = scope.scope_id
          AND prior_generation.generation_id <> claimed.generation_id
    ),
    scope.collector_kind,
    scope.partition_key,
    generation.generation_id,
    claimed.attempt_count,
    claimed.admission_wait_attempts,
    claimed.source_paced_waits,
    claimed.replay_attempt_baseline,
    generation.observed_at,
    generation.ingested_at,
    generation.status,
    generation.trigger_kind,
    COALESCE(generation.freshness_hint, ''),
    COALESCE(scope.payload, '{}'::jsonb),
    -- The claimed row, the fence every later statement of this claim names
    -- with its attempt (#11185). Last, after the projection
    -- listScopeGenerationWorkQuery shares with ScanProjectorWork.
    claimed.work_item_id
FROM claimed
JOIN ingestion_scopes AS scope
  ON scope.scope_id = claimed.scope_id
JOIN scope_generations AS generation
  ON generation.generation_id = claimed.generation_id
`
