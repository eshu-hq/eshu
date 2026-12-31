// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"

// supersedeOrphanedActiveGenerationsQuery retires stale older active
// generations for a scope once a newer same-scope generation is already
// authoritative.
//
// The projector ack/claim paths normally supersede an older active generation
// when the newer generation's projector work commits (see projector_queue_sql.go).
// This query is the standalone defense-in-depth path the liveness sweep runs:
// if two active rows for one scope ever slip past the unique-active index, or a
// newer generation became authoritative without driving the older one to a
// terminal state, the older active is superseded here. The conflict domain is
// scope_id; the write only ever demotes a strictly-older active, never the
// newest one, so it is idempotent under concurrent reducer workers and safe to
// repeat (a second run finds no remaining stale active for the scope).
//
// Parameter order:
//
//	$1 now              (superseded_at stamp)
//	$2 batch limit      (max generations retired per sweep)
const supersedeOrphanedActiveGenerationsQuery = `
WITH stale_active AS (
    SELECT stale.generation_id
    FROM scope_generations AS stale
    WHERE stale.status = 'active'
      AND EXISTS (
          SELECT 1
          FROM scope_generations AS newer
          WHERE newer.scope_id = stale.scope_id
            AND newer.generation_id <> stale.generation_id
            AND newer.status = 'active'
            AND (
                newer.ingested_at > stale.ingested_at
                OR (
                    newer.ingested_at = stale.ingested_at
                    AND newer.generation_id > stale.generation_id
                )
            )
      )
    ORDER BY stale.scope_id, stale.generation_id
    LIMIT $2
)
UPDATE scope_generations AS generation
SET status = 'superseded',
    superseded_at = $1
FROM stale_active
WHERE generation.generation_id = stale_active.generation_id
  AND generation.status = 'active'
RETURNING generation.scope_id, generation.generation_id
`

// generationIntentProgressingPredicate is the #7265 progress gate shared,
// byte for byte, by recoverWedgedActiveGenerationsQuery (as AND NOT) and
// countActiveGenerationsByAgeQuery (as the draining/stuck split). It is true
// when the generation has an actionable outstanding shared intent whose
// projection_domain queue completed any intent, for any generation, inside the
// progress window. Such a generation is draining, not wedged: its downstream
// queue is still moving, and reopening source_local would only launch a
// duplicate canonical replay.
//
// Actionable repeats the recovery gate's exact repo_dependency exclusion: the
// exact family is owned by the shared resolver and never makes a generation
// eligible. Progress is per domain queue, so the probe deliberately does NOT
// filter completions on source_run_id: an exact repo_dependency completion
// proves the repo_dependency queue is moving, which is why a lookalike
// code_import_repo_dependency intent in that domain is draining.
//
// The enclosing query must expose liveness_progress.progressed_domains, the
// DISTINCT projection_domain set completed after the window start. It is one
// InitPlan per statement (an Index Only Scan with skip scan on
// shared_projection_intents_pending_idx); the per-generation probe then reads
// the generation's outstanding intents through
// shared_projection_intents_generation_pending_idx. No index was added
// (#7265).
const generationIntentProgressingPredicate = `EXISTS (
          SELECT 1
          FROM shared_projection_intents AS progress_intent
          WHERE progress_intent.generation_id = generation.generation_id
            AND progress_intent.completed_at IS NULL
            AND NOT (
                progress_intent.projection_domain = 'repo_dependency'
                AND (
                    progress_intent.source_run_id = 'repo_dependency'
                    OR starts_with(progress_intent.source_run_id, 'repo_dependency:')
                )
            )
            AND progress_intent.projection_domain = ANY (liveness_progress.progressed_domains)
      )`

// recoverWedgedActiveGenerationsQuery durably re-drives active generations that
// still have ready downstream blockage after the activation deadline, but only
// when no source-local projector work is already in flight.
//
// A wedged generation is one with outstanding shared-projection intent after
// reducer fact-work drained, but without source-local projector work already
// pending, claimed, running, or retrying, and whose outstanding intents have
// stopped moving: none of them sits in a projection_domain queue that
// completed any intent after $5 (generationIntentProgressingPredicate, #7265).
// A generation failing only that last gate is draining; it is skipped without
// touching its liveness_recovery_attempts budget. Age alone is NOT enough: a healthy
// quiet scope normally stays active and projected (the projected baseline is
// "has been active", see generation_projected_commit.go) with no outstanding
// work, and re-driving those on every poll would burn the liveness budget and
// raise false alarms. During a large bootstrap, shared intents may legitimately
// sit behind reducer backlog or the cross-repository resolver's own queue;
// re-driving source-local projection at that point creates duplicate projector
// work while downstream work is still progressing. A succeeded source-local projector
// row is the normal activation lifecycle state, so it remains eligible for the
// bounded upsert below to reopen when the generation is still wedged after
// reducer work drains and readiness prerequisites are met. The in-flight guard
// only suppresses pending, claimed, running, and retrying projector rows so a
// previous recovery attempt can be processed before the sweep spends more
// budget. This query therefore re-enqueues source-local projector work only for
// generations that are blocked and not already being recovered, which
// re-publishes the canonical-nodes-committed readiness phase over the existing
// facts (no re-clone). It does NOT reopen downstream reducer rows that already
// succeeded for the generation: their re-enqueue is ON CONFLICT DO NOTHING. The
// re-projection therefore must not destroy what those reducers wrote, which is
// why repository_cleanup no longer deletes the re-projected Repository (#7285).
// The re-drive budget lives in the work item payload
// (liveness_recovery_attempts) and is bounded by $2 so a poison scope cannot
// loop forever; once the budget is exhausted the generation is left active for
// an operator to inspect via the recovery endpoint or a manual replay.
//
// The conflict domain is scope_id. ON CONFLICT DO UPDATE makes the re-enqueue
// idempotent under concurrent sweeps and retries: a duplicate re-drive only
// refreshes visibility and increments the bounded budget rather than creating a
// second active row or a second work item.
//
// Parameter order:
//
//	$1 activation deadline   (now minus the activation-deadline window)
//	$2 max recover attempts  (re-drive budget ceiling)
//	$3 batch limit           (max generations re-driven per sweep)
//	$4 now                   (work item visibility/update stamp)
//	$5 progress window start (now minus the progress window)
//
// liveness_progress is deliberately NOT fenced here: Postgres pulls it up so
// the domain set becomes a statement InitPlan feeding the anti-join. Fencing it
// (OFFSET 0) changed the join order and cost 147 ms on the doubled fixture.
// RecoverWedgedActiveGenerationsQuery is the shipped wedged-generation re-drive SQL.
const RecoverWedgedActiveGenerationsQuery = recoverWedgedActiveGenerationsQuery

const recoverWedgedActiveGenerationsQuery = `
WITH wedged AS (
    SELECT
        generation.scope_id,
        generation.generation_id
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    CROSS JOIN (
        SELECT ARRAY(
            SELECT DISTINCT progressed_intent.projection_domain
            FROM shared_projection_intents AS progressed_intent
            WHERE progressed_intent.completed_at > $5
        ) AS progressed_domains
    ) AS liveness_progress
    WHERE generation.status = 'active'
      -- #10566 defense in depth: the synthetic advisory-groups slot scope
      -- is perpetually old and active, which is normal for it, not a
      -- wedge, so the sweep never considers it.
      AND scope.scope_kind <> 'synthetic'
      AND generation.activated_at IS NOT NULL
      AND generation.activated_at < $1
      AND scope.active_generation_id = generation.generation_id
      AND NOT EXISTS (
          SELECT 1
          FROM scope_generations AS newer
          WHERE newer.scope_id = generation.scope_id
            AND newer.generation_id <> generation.generation_id
            AND newer.status IN ('pending', 'active')
      )
      -- Downstream-blockage gate: only a generation with outstanding
      -- shared-projection work is wedged. Healthy quiet projected scopes have
      -- every intent completed and are excluded so they are never re-driven.
      AND EXISTS (
          SELECT 1
          FROM shared_projection_intents AS intent
          WHERE intent.generation_id = generation.generation_id
            AND intent.completed_at IS NULL
            -- Exact cross-repo repo_dependency work is owned by the shared
            -- resolver before and after backward evidence commits. Reopening
            -- source_local cannot advance that queue and can instead launch an
            -- obsolete full canonical replay while the resolver is progressing.
            -- Keep lookalike source runs and other domains actionable.
            AND NOT (
                intent.projection_domain = 'repo_dependency'
                AND (
                    intent.source_run_id = 'repo_dependency'
                    OR starts_with(intent.source_run_id, 'repo_dependency:')
                )
            )
      )
      -- Progress gate (#7265): outstanding work in a domain queue that is still
      -- completing intents is draining, not wedged.
      AND NOT ` + generationIntentProgressingPredicate + `
      -- Normal reducer backlog is progress, not a wedged generation. Do not
      -- re-drive source-local projection until reducer fact-work for the same
      -- generation has drained; otherwise a full-corpus bootstrap can reopen
      -- source_local after the one-shot bootstrap projector has exited.
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS reducer_work
          WHERE reducer_work.stage = 'reducer'
            AND reducer_work.scope_id = generation.scope_id
            AND reducer_work.generation_id = generation.generation_id
            AND reducer_work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter')
      )
      -- A source-local projector row that is genuinely in flight must not be
      -- re-driven out from under it. "In flight" means either queued
      -- (pending/retrying, no active lease owner but still visible to the
      -- next live Claim()) or claimed/running with a lease that has not yet
      -- expired ($4 = now). Do not include succeeded here: a succeeded
      -- source-local row is the normal activation lifecycle state, and the
      -- liveness upsert below must be allowed to reopen it when downstream
      -- blockage still makes the generation wedged.
      --
      -- A claimed/running row whose lease HAS expired is not excluded here:
      -- it is an orphaned claim, not live work. This is the #4464 Bug 2 fix.
      -- The claim SQL (claimProjectorWorkQuery) already ranks an
      -- expired-lease claimed/running row first and reclaims it directly, but
      -- that logic only runs when something calls Claim() again. When the
      -- sole source_local claimer (a one-shot bootstrap-index) dies holding
      -- claims, nothing else in the runtime topology issues that call — the
      -- continuous ingester's depends_on: bootstrap-index:
      -- condition: service_completed_successfully gate means ingester never
      -- starts after a bootstrap-index crash. Without this relaxation the
      -- expired-lease row looked permanently "in flight" to this sweep too,
      -- so the work was neither retried, failed, nor dead-lettered: a
      -- permanent wedge with zero dead-letters.
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS projector_work
          WHERE projector_work.stage = 'projector'
            AND projector_work.domain = 'source_local'
            AND projector_work.scope_id = generation.scope_id
            AND projector_work.generation_id = generation.generation_id
            AND (
                projector_work.status IN ('pending', 'retrying')
                OR (
                    projector_work.status IN ('claimed', 'running')
                    AND projector_work.claim_until > $4
                )
            )
      )
      -- Budget gate. fact_work_items has no unique index over (stage, domain,
      -- scope_id, generation_id): the rebuild-from-facts refinalize prelude
      -- inserts a refinalize_<scope>_<gen> projector/source_local row next to the
      -- canonical projector_<scope>_<gen> row, so a bare scalar subquery here
      -- raised SQLSTATE 21000 and failed the whole sweep. The counter is only
      -- ever written on the canonical row (the upsert below), so the aggregate
      -- reads that value while staying safe for any number of siblings, and
      -- treats the budget as spent if any sibling row reports it spent.
      AND COALESCE(
          (
              SELECT MAX((existing.payload ->> 'liveness_recovery_attempts')::int)
              FROM fact_work_items AS existing
              WHERE existing.stage = 'projector'
                AND existing.domain = 'source_local'
                AND existing.scope_id = generation.scope_id
                AND existing.generation_id = generation.generation_id
          ),
          0
      ) < $2
    ORDER BY generation.activated_at ASC, generation.generation_id ASC
    LIMIT $3
),
re_enqueued AS (
    INSERT INTO fact_work_items (
        work_item_id,
        scope_id,
        generation_id,
        stage,
        domain,
        status,
        attempt_count,
        lease_owner,
        claim_until,
        visible_at,
        last_attempt_at,
        next_attempt_at,
        failure_class,
        failure_message,
        failure_details,
        payload,
        created_at,
        updated_at
    )
    SELECT
        'projector_' || wedged.scope_id || '_' || wedged.generation_id,
        wedged.scope_id,
        wedged.generation_id,
        'projector',
        'source_local',
        'pending',
        0,
        NULL,
        NULL,
        $4,
        NULL,
        NULL,
        NULL,
        NULL,
        NULL,
        jsonb_build_object('liveness_recovery_attempts', 1),
        $4,
        $4
    FROM wedged
    ON CONFLICT (work_item_id) DO UPDATE
    SET status = 'pending',
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = EXCLUDED.visible_at,
        next_attempt_at = NULL,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        payload = jsonb_set(
            COALESCE(fact_work_items.payload, '{}'::jsonb),
            '{liveness_recovery_attempts}',
            to_jsonb(
                -- The wedged CTE already excludes generations at or past the budget
                -- ($2), so a re-driven generation is always below it here. Cap with
                -- LEAST as defense-in-depth so the durable counter can never exceed
                -- the ceiling even if the selection gate changes.
                LEAST(COALESCE((fact_work_items.payload ->> 'liveness_recovery_attempts')::int, 0) + 1, $2)
            )
        ),
        updated_at = EXCLUDED.updated_at,
        reopened_at = ` + queuestore.ReopenedAtUpsertValue + `
    -- Re-verify the in-flight gate at write time, not only at the wedged
    -- CTE's read-time snapshot: a live worker's heartbeat can extend
    -- claim_until (or a fresh Claim() can move status to claimed/running)
    -- between the wedged SELECT and this UPDATE executing. Without this
    -- WHERE, the sweep could clobber that concurrently-renewed claim back to
    -- pending mid-write. Row-level locking on the UPDATE's target row makes
    -- this check atomic with the write.
    WHERE NOT (
        fact_work_items.status IN ('pending', 'retrying')
        OR (
            fact_work_items.status IN ('claimed', 'running')
            AND fact_work_items.claim_until > $4
        )
    )
    RETURNING
        scope_id,
        generation_id,
        (payload ->> 'liveness_recovery_attempts')::int AS liveness_recovery_attempts
)
SELECT scope_id, generation_id, liveness_recovery_attempts
FROM re_enqueued
ORDER BY scope_id, generation_id
`

// countActiveGenerationsByAgeQuery buckets active generations by activation age
// so the liveness gauge and the stuck-generation alarm can report without an
// unbounded scan. The deadline boundary ($2) is the same window the recovery
// sweep uses, so "stuck" in the gauge means "eligible for recovery".
//
// The stuck bucket is the wedged-generation alarm and must match the recovery
// gate: a generation is only stuck when it has aged past the deadline AND has
// real downstream blockage owned by source-local replay (an outstanding
// shared_projection_intents row, completed_at IS NULL, excluding exact
// cross-repo repo_dependency work) after reducer
// fact-work for the same generation has drained, with no source-local projector
// row already in flight. A healthy quiet projected scope that merely aged or a
// busy full-corpus bootstrap scope still moving through reducer work/readiness
// is counted aging, never stuck, so the alarm does not fire on normal idle
// installations or reducer/backfill backlog. Another unresolved same-scope
// generation also owns forward progress, matching the recovery sweep's gate.
//
// A generation that passes every stuck gate but still has an actionable
// outstanding intent in a domain queue that completed work after $4 is
// counted draining (generationIntentProgressingPredicate, #7265): the sweep
// skips it, so stuck keeps meaning "eligible for recovery".
//
// Parameter order:
//
//	$1 aging boundary   (now minus half the activation deadline)
//	$2 stuck boundary   (now minus the activation deadline)
//	$3 now              (lease-expiry comparison for the in-flight gate)
//	$4 progress window start (now minus the progress window)
//
// liveness_progress IS fenced here (OFFSET 0). The progress EXISTS sits in a
// CASE, so it stays a correlated SubPlan; without the fence the domain set is
// pulled back inside it, the planner charges that InitPlan to every row, and
// the inflated estimate (about 7M) triggers JIT inlining and optimization,
// which alone cost about 260 ms on the #7265 fixture.
const countActiveGenerationsByAgeQuery = `
SELECT
    CASE
        WHEN generation.activated_at IS NULL THEN 'fresh'
        WHEN generation.activated_at < $2 AND EXISTS (
            SELECT 1
            FROM shared_projection_intents AS intent
            WHERE intent.generation_id = generation.generation_id
              AND intent.completed_at IS NULL
              AND NOT (
                  intent.projection_domain = 'repo_dependency'
                  AND (
                      intent.source_run_id = 'repo_dependency'
                      OR starts_with(intent.source_run_id, 'repo_dependency:')
                  )
              )
        ) AND NOT EXISTS (
            SELECT 1
            FROM fact_work_items AS reducer_work
            WHERE reducer_work.stage = 'reducer'
              AND reducer_work.scope_id = generation.scope_id
              AND reducer_work.generation_id = generation.generation_id
              AND reducer_work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter')
        ) AND NOT EXISTS (
            -- Mirrors recoverWedgedActiveGenerationsQuery's in-flight gate: a
            -- claimed/running row only counts as in-flight while its lease is
            -- still live ($3 = now). An expired lease is an orphaned claim,
            -- not live work, so it must not keep the alarm from firing (#4464
            -- Bug 2) — the stuck bucket must match what the recovery sweep
            -- will actually re-drive.
            SELECT 1
            FROM fact_work_items AS projector_work
            WHERE projector_work.stage = 'projector'
              AND projector_work.domain = 'source_local'
              AND projector_work.scope_id = generation.scope_id
              AND projector_work.generation_id = generation.generation_id
              AND (
                  projector_work.status IN ('pending', 'retrying')
                  OR (
                      projector_work.status IN ('claimed', 'running')
                      AND projector_work.claim_until > $3
                  )
              )
        ) AND NOT EXISTS (
            SELECT 1
            FROM scope_generations AS newer
            WHERE newer.scope_id = generation.scope_id
              AND newer.generation_id <> generation.generation_id
              AND newer.status IN ('pending', 'active')
        ) THEN CASE
            WHEN ` + generationIntentProgressingPredicate + ` THEN 'draining'
            ELSE 'stuck'
        END
        WHEN generation.activated_at < $1 THEN 'aging'
        ELSE 'fresh'
    END AS age_bucket,
    COUNT(*) AS generation_count
FROM scope_generations AS generation
CROSS JOIN (
    SELECT ARRAY(
        SELECT DISTINCT progressed_intent.projection_domain
        FROM shared_projection_intents AS progressed_intent
        WHERE progressed_intent.completed_at > $4
    ) AS progressed_domains
    OFFSET 0
) AS liveness_progress
WHERE generation.status = 'active'
GROUP BY age_bucket
`
