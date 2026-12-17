-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
--
-- Frozen pre-change reference for the claim CTE scan cleanup: the full
-- claimReducerWorkBatchQuery at base commit 90ba976df3, before
-- active_reducer_work moved ahead of the stale gate, readiness inlined
-- into base, the dead gate columns were deleted, source_heads and
-- candidate switched to reps.not_live_fenced, and candidate started
-- carrying (conflict_domain, ckey) into locked_fenced.
-- Machine-derived, never hand-copied: a temporary dump test wrote
-- claimReducerWorkBatchQuery verbatim from a clean base tree. The new
-- side of the differential always derives from the shipped query at
-- test time.

WITH reducer_claim_readiness_domains(domain, gate_class, acceptance_unit_source) AS (
    VALUES
        ('aws_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('aws_cloud_image_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('cloud_resource_ownership_correlation', 'cloud_resource_uid', 'payload_entity_key'),
        ('terraform_state_cloud_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('azure_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('gcp_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('workload_cloud_relationship_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('observability_coverage_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_can_assume_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_escalation_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_can_perform_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_logs_to_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_external_principal_grant_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('rds_posture_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('iam_instance_profile_role_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('ec2_internet_exposure_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('ec2_instance_identity_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('s3_internet_exposure_materialization', 'cloud_resource_uid', 'payload_entity_key'),
        ('kubernetes_correlation_materialization', 'kubernetes_workload_uid', 'payload_entity_key'),
        ('kubernetes_topology_materialization', 'kubernetes_workload_uid', 'payload_entity_key'),
        ('security_group_reachability_materialization', 'security_group_reachability', 'payload_entity_key'),
        ('ec2_uses_profile_materialization', 'ec2_scope_prefix', 'scope_prefix'),
        ('ec2_block_device_kms_posture_materialization', 'ec2_scope_prefix', 'scope_prefix')
),
stale_gate_rows AS MATERIALIZED (
    SELECT work.work_item_id,
           work.scope_id,
           work.generation_id,
           work.stage,
           work.domain,
           work.status,
           work.payload
    FROM fact_work_items AS work
    WHERE work.stage = 'reducer'
      AND work.status IN ('pending', 'retrying')
      AND ($2::text[] IS NULL OR work.domain = ANY($2::text[]))
      AND NOT EXISTS (
          SELECT 1
          FROM (
              SELECT active_generation_id, scope_id
              FROM ingestion_scopes
              WHERE active_generation_id IS NOT NULL
              OFFSET 0
          ) AS active_scope
          WHERE active_scope.active_generation_id = work.generation_id
            AND active_scope.scope_id = work.scope_id
      )
),
stale_reducer_candidates AS MATERIALIZED (
    SELECT stale.work_item_id
    FROM stale_gate_rows AS stale
    CROSS JOIN LATERAL (
        SELECT scope.scope_id,
               scope.active_generation_id,
               active_generation.generation_id AS present_active_generation_id,
               active_generation.ingested_at AS active_ingested_at
        FROM ingestion_scopes AS scope
        LEFT JOIN scope_generations AS active_generation
          ON active_generation.generation_id = scope.active_generation_id
         AND active_generation.scope_id = scope.scope_id
        WHERE scope.scope_id = stale.scope_id
        OFFSET 0
    ) AS scope
    JOIN scope_generations AS stale_generation
      ON stale_generation.scope_id = stale.scope_id
     AND stale_generation.generation_id = stale.generation_id
    WHERE stale.stage = 'reducer'
      AND stale.status IN ('pending', 'retrying')
      AND ($2::text[] IS NULL OR stale.domain = ANY($2::text[]))
      AND (
        (
          scope.present_active_generation_id IS NOT NULL
          AND stale.generation_id <> scope.active_generation_id
          AND (
            stale_generation.ingested_at < scope.active_ingested_at
            OR (
              stale_generation.ingested_at = scope.active_ingested_at
              AND stale_generation.generation_id < scope.active_generation_id
            )
          )
          AND (
            NOT EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_domains AS supersede_readiness_req
          WHERE supersede_readiness_req.domain = stale.domain
            AND (
                stale.domain <> 'observability_coverage_materialization'
                OR (
                    COALESCE(stale.payload->>'reason', '') <> 'observability source facts observed'
                    AND COALESCE(NULLIF(stale.payload->>'entity_key', ''), stale.scope_id) NOT LIKE 'observability_topology:%'
                )
            )
            AND NOT EXISTS (
                SELECT 1
                FROM domain_readiness_gates AS supersede_readiness_phase
                WHERE supersede_readiness_phase.scope_id = stale.scope_id
                  AND supersede_readiness_phase.generation_id = stale.generation_id
                  AND supersede_readiness_phase.gate_class = supersede_readiness_req.gate_class
                  AND supersede_readiness_phase.gate_unit_id = CASE supersede_readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(stale.payload->>'entity_key', ''), stale.scope_id)
                      WHEN 'scope_prefix' THEN stale.scope_id
                      ELSE stale.scope_id
                      END
                  AND supersede_readiness_phase.ready = TRUE
            )
      )
            OR NOT EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_domains AS supersede_active_readiness_req
          WHERE supersede_active_readiness_req.domain = stale.domain
            AND (
                stale.domain <> 'observability_coverage_materialization'
                OR (
                    COALESCE(stale.payload->>'reason', '') <> 'observability source facts observed'
                    AND COALESCE(NULLIF(stale.payload->>'entity_key', ''), stale.scope_id) NOT LIKE 'observability_topology:%'
                )
            )
            AND NOT EXISTS (
                SELECT 1
                FROM domain_readiness_gates AS supersede_active_readiness_phase
                WHERE supersede_active_readiness_phase.scope_id = stale.scope_id
                  AND supersede_active_readiness_phase.generation_id = scope.active_generation_id
                  AND supersede_active_readiness_phase.gate_class = supersede_active_readiness_req.gate_class
                  AND supersede_active_readiness_phase.gate_unit_id = CASE supersede_active_readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(stale.payload->>'entity_key', ''), stale.scope_id)
                      WHEN 'scope_prefix' THEN stale.scope_id
                      ELSE stale.scope_id
                      END
                  AND supersede_active_readiness_phase.ready = TRUE
            )
      )
          )
        )
        OR (
          scope.active_generation_id IS NULL
          AND stale_generation.status = 'superseded'
        )
      )
      AND NOT (
        stale.domain = 'supply_chain_impact'
        AND COALESCE(stale.payload->>'trigger', '') <> 'manifest_dependency'
        AND (
          COALESCE(stale.payload->>'fanout_owed', '') = 'true'
          OR CASE
               WHEN jsonb_typeof(stale.payload->'fanout_remaining') = 'array'
               THEN jsonb_array_length(stale.payload->'fanout_remaining') > 0
               ELSE FALSE
             END
        )
      )
      AND (stale.domain <> 'crossplane_satisfied_by_materialization'
           OR EXISTS (
             SELECT 1
             FROM fact_work_items AS carrier
             JOIN scope_generations AS carrier_generation
               ON carrier_generation.scope_id = carrier.scope_id
              AND carrier_generation.generation_id = carrier.generation_id
             WHERE carrier.stage = 'reducer'
               AND carrier.domain = 'crossplane_satisfied_by_materialization'
               AND carrier.scope_id = stale.scope_id
               AND carrier.work_item_id <> stale.work_item_id
               AND carrier.status IN ('pending', 'retrying', 'claimed', 'running')
               AND (carrier_generation.ingested_at > stale_generation.ingested_at
                    OR (carrier_generation.ingested_at = stale_generation.ingested_at
                        AND carrier_generation.generation_id > stale_generation.generation_id))))
),
-- live_fence_keys: single global scan of all claimed/running reducer
-- rows (#10630 step 2, #11916, #11941 Wave 11B-PR1), feeding both
-- expired-aware conflict-key fencing and live (claim_until > $1) tallies.
live_fence_keys AS MATERIALIZED (
    SELECT
        work_item_id,
        domain,
        conflict_domain,
        COALESCE(conflict_key, scope_id) AS ckey,
        claim_until,
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown') AS reducer_source_system
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
),
reducer_source_inflight AS MATERIALIZED (
    SELECT
        reducer_source_system,
        count(*) AS reducer_source_inflight_count
    FROM live_fence_keys
    WHERE claim_until > $1
      AND ($2::text[] IS NULL OR domain = ANY($2::text[]))
    GROUP BY reducer_source_system
),
-- #8024: per-domain inflight tally feeding the idle-domain ordering key in
-- the locked CTE. Reads live_fence_keys with a live lease (claim_until > $1),
-- grouped by domain instead of source_system, so a ready row of a domain
-- with no inflight work sorts ahead of an older same-source backlog that is
-- already being worked.
reducer_domain_inflight AS MATERIALIZED (
    SELECT
        domain AS reducer_domain,
        count(*) AS reducer_domain_inflight_count
    FROM live_fence_keys
    WHERE claim_until > $1
    GROUP BY domain
),
active_reducer_work AS MATERIALIZED (
    SELECT
        work_item_id,
        domain,
        scope_id,
        generation_id,
        conflict_domain,
        COALESCE(conflict_key, scope_id) AS ckey,
        updated_at,
        status,
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown') AS reducer_source_system,
        jsonb_build_object('entity_key', payload->>'entity_key', 'reason', payload->>'reason') AS payload
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      -- #6828: visibility runs on the clock that stamped the row: the $1
      -- arm covers app-stamped retry rows and simulated clocks, the pending
      -- arm covers trigger-stamped reopened rows on the database clock.
      AND (visible_at IS NULL OR visible_at <= $1 OR (status = 'pending' AND visible_at <= clock_timestamp()))
      AND (claim_until IS NULL OR claim_until <= $1)
      AND ($2::text[] IS NULL OR domain = ANY($2::text[]))
),
readiness_missing AS MATERIALIZED (
    SELECT w.work_item_id
    FROM active_reducer_work AS w
    WHERE EXISTS (
          SELECT 1
          FROM reducer_claim_readiness_domains AS readiness_req
          WHERE readiness_req.domain = w.domain
            AND (
                w.domain <> 'observability_coverage_materialization'
                OR (
                    COALESCE(w.payload->>'reason', '') <> 'observability source facts observed'
                    AND COALESCE(NULLIF(w.payload->>'entity_key', ''), w.scope_id) NOT LIKE 'observability_topology:%'
                )
            )
            AND NOT EXISTS (
                SELECT 1
                FROM domain_readiness_gates AS readiness_phase
                WHERE readiness_phase.scope_id = w.scope_id
                  AND readiness_phase.generation_id = w.generation_id
                  AND readiness_phase.gate_class = readiness_req.gate_class
                  AND readiness_phase.gate_unit_id = CASE readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(w.payload->>'entity_key', ''), w.scope_id)
                      WHEN 'scope_prefix' THEN w.scope_id
                      ELSE w.scope_id
                      END
                  AND readiness_phase.ready = TRUE
            )
      )
),
-- base: the shared readiness gate read through a JOIN from the precomputed
-- gate CTEs above (#10565 step 1, #11941 Wave 11B-PR1) over the single narrow
-- active_reducer_work scan. projector_ok and semantic_ok stay as constant
-- true columns because the representative builders and the funnel census
-- still read them; the NornicDB gates behind them were deleted in #12918, so
-- no row is fenced here any more.
base AS MATERIALIZED (
    SELECT
        active_reducer_work.work_item_id,
        active_reducer_work.domain,
        active_reducer_work.scope_id,
        active_reducer_work.generation_id,
        active_reducer_work.conflict_domain,
        active_reducer_work.ckey,
        active_reducer_work.updated_at,
        active_reducer_work.status,
        active_reducer_work.reducer_source_system,
        CASE WHEN active_reducer_work.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS is_search_doc,
        CASE WHEN active_reducer_work.status IN ('claimed', 'running') THEN 0 ELSE 1 END AS claimed_running_first,
        (readiness_missing.work_item_id IS NULL) AS readiness_ok,
        true AS projector_ok,
        true AS semantic_ok
    FROM active_reducer_work
    LEFT JOIN readiness_missing
      ON readiness_missing.work_item_id = active_reducer_work.work_item_id
    WHERE NOT EXISTS (
        -- #10863: stale-generation rows are fenced read-only here; the
        -- periodic sweep terminalizes them out of band, so a fenced row
        -- stays pending (diagnosable, replayable) until it runs.
        SELECT 1
        FROM stale_reducer_candidates AS superseded
        WHERE superseded.work_item_id = active_reducer_work.work_item_id
    )
),
-- reps_ranked / reps: representative and fairness windows computed once over
-- the whole readiness-gated candidate set, replacing the correlated
-- "same"/"fair_same"/"fair_peer" subqueries that used to re-derive this per
-- row. Two CTE levels are required: Postgres forbids nesting a window
-- function call (row_number()) inside another window aggregate in the same
-- SELECT list, so fair_same_rn must be materialized in reps_ranked before
-- reps can build the conditional running-sum peer_flag/fair-rank on top of
-- it.
reps_ranked AS MATERIALIZED (
    SELECT
        base.*,
        row_number() OVER w_same     AS same_rn,
        row_number() OVER w_fairsame AS fair_same_rn,
        (lfk.ckey IS NULL OR (lfk.holder_count = 1 AND lfk.holder_work_item_id = base.work_item_id)) AS not_live_fenced
    FROM base
    LEFT JOIN (
        SELECT
            conflict_domain,
            ckey,
            count(*) AS holder_count,
            min(work_item_id) AS holder_work_item_id
        FROM live_fence_keys
        GROUP BY conflict_domain, ckey
    ) AS lfk
      ON lfk.conflict_domain = base.conflict_domain
     AND lfk.ckey = base.ckey
    WHERE readiness_ok
    WINDOW
        w_same     AS (PARTITION BY base.conflict_domain, base.ckey
                       ORDER BY claimed_running_first ASC, is_search_doc ASC, updated_at ASC, work_item_id ASC),
        w_fairsame AS (PARTITION BY base.conflict_domain, base.ckey
                       ORDER BY is_search_doc ASC, updated_at ASC, work_item_id ASC)
),
reps AS MATERIALIZED (
    SELECT
        reps_ranked.*,
        CASE WHEN fair_same_rn = 1 AND projector_ok AND semantic_ok AND not_live_fenced THEN 1 ELSE 0 END AS peer_flag,
        (
            sum(CASE WHEN fair_same_rn = 1 AND projector_ok AND semantic_ok AND not_live_fenced THEN 1 ELSE 0 END) OVER (
                PARTITION BY domain
                ORDER BY updated_at ASC, work_item_id ASC
                ROWS UNBOUNDED PRECEDING
            )
            - CASE WHEN fair_same_rn = 1 AND projector_ok AND semantic_ok AND not_live_fenced THEN 1 ELSE 0 END
        ) AS reducer_domain_fair_rank
    FROM reps_ranked
),
-- representative fence: the #4137 conflict-key representative is the
-- reps.same_rn = 1 row (one per (conflict_domain, ckey), ranked once by the
-- w_same window). The candidate CTE below expresses the "this row IS its
-- conflict key's representative" fence directly as reps.same_rn = 1 — no
-- separate same-representative CTE and no correlated ORDER BY ... LIMIT 1
-- subquery, which was the #3624 O(N^2) per-candidate re-scan and is removed.
-- The live-lease fence below it reads the once-per-claim live_fence_keys
-- set (#10630 step 2) instead of re-probing fact_work_items per row.
-- source_heads (#11891): filter to admitted representatives (same_rn = 1,
-- projector_ok, semantic_ok, not live-fenced) so a shadowed or live-fenced
-- oldest row never strips reducer_source_fair_rank = 0 from its
-- (domain, reducer_source_system) pair; kept materialized so the planner does
-- not re-inline it into candidate.
source_heads AS MATERIALIZED (
    SELECT work_item_id
    FROM (
        SELECT
            work_item_id,
            row_number() OVER (
                PARTITION BY domain, reducer_source_system
                ORDER BY is_search_doc ASC, updated_at ASC, work_item_id ASC
            ) AS src_rn
        FROM reps
        WHERE reps.same_rn = 1
          AND reps.projector_ok
          AND reps.semantic_ok
          AND NOT EXISTS (
              SELECT 1
              FROM live_fence_keys
              WHERE live_fence_keys.conflict_domain = reps.conflict_domain
                AND live_fence_keys.ckey = reps.ckey
                AND live_fence_keys.work_item_id <> reps.work_item_id
          )
    ) sh
    WHERE sh.src_rn = 1
),
candidate AS (
    -- #10916: every column this CTE reads (work_item_id, generation_id,
    -- domain, conflict_domain, ckey, updated_at) already rides on reps from
    -- base, snapshot-identical by construction, so candidate reads reps
    -- directly instead of joining back to fact_work_items by primary key.
    -- The lock arms below keep their fact_work_items lock_target probes:
    -- those re-read the live row for the EvalPlanQual recheck, which a
    -- snapshot column cannot replace.
    SELECT
        reps.work_item_id,
        reps.generation_id,
        -- #10865 reclaim_rank: expired claimed/running holds sort first at
        -- the batch LIMIT (projector #10480 twin). Only status is tested
        -- because base already admits solely unleased rows (claim_until IS
        -- NULL or past), so no live lease can reach this CASE — every
        -- claimed/running row here is an expired (or anomalous NULL-lease)
        -- hold awaiting reclaim. Without this lead the hold rewrites its
        -- own updated_at at claim time and sorts after older pending rows
        -- at every updated_at tie-break, starving behind any backlog
        -- deeper than the batch.
        CASE WHEN reps.status IN ('claimed', 'running') THEN 0 ELSE 1 END AS reclaim_rank,
        CASE WHEN reps.domain = 'eshu_search_document' THEN 1 ELSE 0 END AS reducer_domain_priority,
        COALESCE(source_counts.reducer_source_inflight_count, 0) AS reducer_source_inflight_count,
        CASE WHEN reps.work_item_id = source_heads.work_item_id THEN 0 ELSE 1 END AS reducer_source_fair_rank,
        reps.reducer_domain_fair_rank AS reducer_domain_fair_rank,
        COALESCE(domain_counts.reducer_domain_inflight_count, 0) AS reducer_domain_inflight_count,
        reps.updated_at AS updated_at
    FROM reps
    LEFT JOIN reducer_source_inflight AS source_counts
      ON source_counts.reducer_source_system = reps.reducer_source_system
    LEFT JOIN reducer_domain_inflight AS domain_counts
      ON domain_counts.reducer_domain = reps.domain
    LEFT JOIN source_heads
      ON source_heads.work_item_id = reps.work_item_id
    WHERE reps.same_rn = 1
      AND reps.projector_ok
      AND reps.semantic_ok
      -- #10630 step 2, #11916: the #4137 lease fence reads the once-per-claim
      -- live_fence_keys set (all claimed/running reducer rows regardless of
      -- claim_until, matching fact_work_items_reducer_live_lease_uniq and
      -- this claim). Comparing live_fence_keys.work_item_id <> reps.work_item_id
      -- fences every sibling behind an expired unready or cross-domain holder
      -- while letting a ready expired holder reclaim itself cleanly.
      AND NOT EXISTS (
          SELECT 1
          FROM live_fence_keys
          WHERE live_fence_keys.conflict_domain = reps.conflict_domain
            AND live_fence_keys.ckey = reps.ckey
            AND live_fence_keys.work_item_id <> reps.work_item_id
      )
),
-- #10972: gate-waited generations. A drain gate holds its lane while its last
-- committed chunk is still draining, so that chunk's generation waits in the
-- queue behind unrelated backlog (measured: one vuln generation pending 8h+
-- while the same machinery drains other sources ~30x faster). This CTE names
-- the generations a gate currently waits on so the rest arm below can spend
-- one batch slot unblocking them instead of deepening the hold. It sits after
-- 'candidate' (not in the shared upstream chain) so the funnel counts, which
-- compose only through 'candidate', and the frozen pre-#10916 chain the
-- rejoin-removal guard compares, stay byte-identical. It is a UNION of
-- per-gate arms; the NVD baseline drain is the first arm. A year qualifies
-- while its checkpoint is incomplete and names a last committed chunk: a
-- drained generation drops out on its own because none of its rows are live
-- candidates anymore (its work items are terminal), and a completed year
-- drops out by the year_complete fence. The second baseline arm covers the
-- older windows of the same incomplete years: the checkpoint trails the
-- newest committed chunk, so a window committed earlier whose reducer never
-- ran is invisible to the first arm and would fall back to FIFO behind the
-- whole backlog (#11366). A row qualifies while its scope names its year's
-- baseline family (the pinned vuln-intel://nvd/_baseline/<run>/<year>/
-- form, matched by strpos prefix so run ids with pattern characters stay
-- literal) and the row is live; terminal rows never join, and a completed
-- year drops out by the year_complete fence on its checkpoint row, exactly
-- like the first arm. Claim-time fences (stale, readiness, live-lease)
-- still apply in the lock arms, so a waited-on row that fails any of them
-- is not claimable here either. MATERIALIZED like the other gate sets:
-- read once per claim.
gate_waited_generations AS MATERIALIZED (
    SELECT c.last_generation_id AS waited_generation_id,
           MIN(c.updated_at) AS gate_wait_since
    FROM vulnerability_nvd_baseline_checkpoints AS c
    WHERE NOT c.year_complete
      AND c.last_generation_id <> ''
    GROUP BY c.last_generation_id
    UNION
    SELECT work.generation_id AS waited_generation_id,
           MIN(c.updated_at) AS gate_wait_since
    FROM vulnerability_nvd_baseline_checkpoints AS c
    JOIN fact_work_items AS work
      ON work.stage = 'reducer'
     AND work.status IN ('pending', 'retrying', 'claimed', 'running')
     AND work.generation_id <> ''
     AND work.generation_id <> c.last_generation_id
     AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1
     AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/' || c.baseline_run_id || '/' || c.year::text || '/') = 1
    WHERE NOT c.year_complete
    GROUP BY work.generation_id
),
locked_search_doc_reserved AS MATERIALIZED (
    -- #10568 search_doc_reserved: one reserved claim slot per batch for the
    -- oldest ready eshu_search_document candidate. The claim orders by
    -- reducer_domain_priority ASC first and eshu_search_document is the only
    -- priority-1 domain, so any priority-0 backlog deeper than the batch LIMIT
    -- starves it outright. The reserved arm takes at most one row (k = 1); the
    -- rest arm below fills the remaining LIMIT - 1 slots with the unchanged
    -- ordering, and takes the full LIMIT when no search-doc candidate is ready
    -- (zero idle capacity loss). Advisory impact is bounded structurally: at
    -- most 1 batch slot per claim whenever a search-doc row is ready, 0
    -- otherwise, regardless of advisory backlog depth or worker count.
    -- This arm locks via the same lock_target predicates with identical
    -- EvalPlanQual row-self lease/visibility/status recheck as locked_rest,
    -- so a row another worker claimed between our snapshot and this lock is
    -- dropped in either arm. SKIP LOCKED never blocks, so the second locking
    -- arm adds no deadlock edge: workers still never wait on each other.
    -- MATERIALIZED: the rest arm anti-joins this output, so it must be
    -- evaluated once with its locks taken once, not inlined per reference.
    -- The lock is a per-candidate LATERAL primary-key probe, not a join the
    -- planner can reorder: referencing candidate from two arms materializes
    -- it, and with stale statistics a plain join flips to an outer scan over
    -- every lock_target row with the candidate re-scanned per row (measured
    -- +37 ms of lock tail on the stale-heavy fixture, unbounded at
    -- production table size). LATERAL fixes the candidate side as the outer
    -- loop whatever the statistics say. The ordered subquery (OFFSET 0
    -- keeps its order as the outer loop's path) lets LIMIT stop pulling
    -- candidates once the arm fills, so rows are lock-probed in claim order
    -- and SKIP LOCKED passes over a concurrently locked candidate to the
    -- next one exactly as the plain join did.
    SELECT ordered_candidate.*
    FROM (
        -- #10972: the gate-boosted slot lives in the rest arm only; this
        -- arm takes at most one priority-1 (eshu_search_document) row, and
        -- gating generations are scope-namespaced baseline generations that
        -- do not match a search-doc row's generation in practice, so the constant keeps
        -- the UNION shape without changing what this arm admits.
        -- #12918: guard with $5 > 1 so single-item claims (Claim -> ClaimBatch(ctx, 1))
        -- never let priority-1 search-doc rows preempt 100% of priority-0 work.
        SELECT candidate.*, 1 AS gate_boost
        FROM candidate
        WHERE candidate.reducer_domain_priority = 1
          AND $5 > 1
        ORDER BY candidate.reclaim_rank ASC, candidate.updated_at ASC, candidate.work_item_id ASC
        OFFSET 0
    ) AS ordered_candidate
    JOIN LATERAL (
        SELECT lock_target.work_item_id
        FROM fact_work_items AS lock_target
        WHERE lock_target.stage = 'reducer'
          AND lock_target.work_item_id = ordered_candidate.work_item_id
          -- #10863: recheck the stale-generation gate on the locked row,
          -- beside the lease rechecks below, so hand-out refusal does not
          -- rest on the snapshot candidate set alone.
          AND NOT EXISTS (
              SELECT 1
              FROM stale_reducer_candidates AS gate_stale
              WHERE gate_stale.work_item_id = lock_target.work_item_id
          )
          AND lock_target.status IN ('pending', 'retrying', 'claimed', 'running')
          AND (lock_target.claim_until IS NULL OR lock_target.claim_until <= $1)
          -- #6828: stamp-clock visibility, matching the base candidate filter
          -- above; a Go-only recheck here would reintroduce the skew flake by
          -- dropping trigger-reopened rows the base filter admitted.
          AND (lock_target.visible_at IS NULL OR lock_target.visible_at <= $1 OR (lock_target.status = 'pending' AND lock_target.visible_at <= clock_timestamp()))
        FOR UPDATE OF lock_target SKIP LOCKED
    ) AS lock_target ON true
    ORDER BY ordered_candidate.reclaim_rank ASC, ordered_candidate.updated_at ASC, ordered_candidate.work_item_id ASC
    LIMIT 1
),
locked_rest AS (
    -- Same per-candidate LATERAL lock as the reserved arm (see its comment):
    -- the candidate side stays the outer loop and lock_target is probed by
    -- primary key, so stale statistics cannot flip this arm into an outer
    -- scan over fact_work_items.
    SELECT ordered_candidate.*
    FROM (
        SELECT candidate.*,
            -- #10972: gate boost. At most one boosted row per claim: among
            -- live candidates of gate-waited generations, only the
            -- oldest-waiting generation's oldest row sorts first
            -- (gate_boost 0); every other row, gating or not, keeps its
            -- ordinary key (gate_boost 1), so non-gating relative order is
            -- unchanged. A drained or completed year contributes no live
            -- candidate rows, so the tier auto-expires. This only reorders
            -- for the lock loop below; admission still runs every
            -- claim-time fence. The named window keeps the PARTITION BY /
            -- ORDER BY beside the CASE that consumes them.
            CASE WHEN gate.waited_generation_id IS NOT NULL AND ROW_NUMBER() OVER w_gate_boost = 1
                THEN 0 ELSE 1 END AS gate_boost
        FROM candidate
        LEFT JOIN gate_waited_generations AS gate
          ON gate.waited_generation_id = candidate.generation_id
        -- Anti-join the reserved row so it is never claimed twice in one
        -- batch. A LEFT JOIN ... IS NULL keeps the lock/claim tail free of
        -- per-row SubPlan gates (NOT EXISTS would add one); the join is on
        -- this statement's own reserved output, so no concurrent-write
        -- hazard.
        LEFT JOIN locked_search_doc_reserved AS search_doc_taken
          ON search_doc_taken.work_item_id = candidate.work_item_id
        WHERE search_doc_taken.work_item_id IS NULL
        WINDOW w_gate_boost AS (
            PARTITION BY (gate.waited_generation_id IS NOT NULL)
            ORDER BY gate.gate_wait_since ASC NULLS LAST, candidate.updated_at ASC, candidate.work_item_id ASC
        )
        -- #10865: reclaim_rank ASC leads every key below, so an expired
        -- claimed/running hold takes a slot ahead of ordinary waiting rows;
        -- the keys below keep their relative order, so pending-only batches
        -- claim exactly as before.
        -- #8024: reducer_domain_inflight_count ASC sits after the fairness
        -- ranks and before the updated_at tie-break, so a ready row of a
        -- domain with no inflight work takes a slot ahead of an older
        -- same-source backlog without disturbing the #3385 cross-domain
        -- interleave (which ties at 0 = 0 when neither domain holds leases).
        -- gate_boost stays unqualified on purpose: it is this SELECT's own
        -- output alias, not a candidate column, so a candidate. prefix would
        -- fail to resolve (same reason the outer ORDER BY below stays
        -- unqualified per #10568).
        ORDER BY candidate.reclaim_rank ASC, gate_boost ASC, candidate.reducer_domain_priority ASC, candidate.reducer_source_inflight_count ASC, candidate.reducer_source_fair_rank ASC, candidate.reducer_domain_fair_rank ASC, candidate.reducer_domain_inflight_count ASC, candidate.updated_at ASC, candidate.work_item_id ASC
        OFFSET 0
    ) AS ordered_candidate
    JOIN LATERAL (
        SELECT lock_target.work_item_id
        FROM fact_work_items AS lock_target
        -- Re-apply the row-self lease/visibility/status predicates on the
        -- ACTUAL locked row. candidate is evaluated from the statement
        -- snapshot, but under Read Committed the FOR UPDATE row lock
        -- re-fetches the latest committed version of lock_target and re-runs
        -- THIS locking level's quals against it (EvalPlanQual recheck).
        -- Without these predicates the only qual is the id join to the
        -- snapshot candidate set, so a row another worker claimed and
        -- committed between our snapshot and this lock still matches and its
        -- fresh lease would be overwritten (lease theft / duplicate work).
        -- Re-checking status and claim_until/visible_at here drops such a
        -- row exactly as the pre-rewrite query did when FOR UPDATE SKIP
        -- LOCKED sat directly on the predicate-bearing candidate SELECT.
        -- These are a strict subset of base's WHERE, so in the uncontended
        -- case (lock_target == the snapshot row) they are a no-op and the
        -- claimed candidate set is unchanged.
        WHERE lock_target.stage = 'reducer'
          AND lock_target.work_item_id = ordered_candidate.work_item_id
          -- #10863: recheck the stale-generation gate on the locked row,
          -- beside the lease rechecks below, so hand-out refusal does not
          -- rest on the snapshot candidate set alone.
          AND NOT EXISTS (
              SELECT 1
              FROM stale_reducer_candidates AS gate_stale
              WHERE gate_stale.work_item_id = lock_target.work_item_id
          )
          AND lock_target.status IN ('pending', 'retrying', 'claimed', 'running')
          AND (lock_target.claim_until IS NULL OR lock_target.claim_until <= $1)
          -- #6828: stamp-clock visibility, matching the base candidate filter
          -- above; a Go-only recheck here would reintroduce the skew flake by
          -- dropping trigger-reopened rows the base filter admitted.
          AND (lock_target.visible_at IS NULL OR lock_target.visible_at <= $1 OR (lock_target.status = 'pending' AND lock_target.visible_at <= clock_timestamp()))
        FOR UPDATE OF lock_target SKIP LOCKED
    ) AS lock_target ON true
    -- #10568: the fairness keys are spelled unqualified here: ORDER BY binds
    -- simple names to this SELECT's output columns (ordered_candidate.*), so
    -- the sort is identical to the qualified form, and the literal stays the
    -- pinned source-fairness contract. The inner copy above stays
    -- candidate-qualified for clarity beside the reserved anti-join, whose
    -- output carries the same column names.
    ORDER BY reclaim_rank ASC, gate_boost ASC, reducer_domain_priority ASC, reducer_source_inflight_count ASC, reducer_source_fair_rank ASC, reducer_domain_fair_rank ASC, reducer_domain_inflight_count ASC, updated_at ASC, work_item_id ASC
    -- The reserved arm took COUNT(*) rows (0 or 1); the rest arm fills what
    -- remains of the batch. The scalar subquery plans as an InitPlan, not a
    -- per-row SubPlan, and falls back to the full $5 when nothing reserved.
    LIMIT ($5 - (SELECT COUNT(*) FROM locked_search_doc_reserved))
),
locked AS (
    SELECT work_item_id, ROW_NUMBER() OVER () AS priority_ord
    FROM (
        SELECT * FROM locked_search_doc_reserved
        UNION ALL
        SELECT * FROM locked_rest
    ) AS locked_priority
),
-- #12143: non-blocking per-conflict-key transaction advisory fence before
-- updating fact_work_items. Concurrent ClaimBatch callers on distinct lanes
-- can lock distinct work_item_id rows (SKIP LOCKED never blocks across
-- different rows) that share >=2 (conflict_domain, ckey) values in opposite
-- priority order; updating those rows directly enters cyclic
-- XactLockTableWait on fact_work_items_reducer_live_lease_uniq (SQLSTATE
-- 40P01). Sorting the bounded locked set (<= $5 rows) deterministically and
-- gating entry to claimed with pg_try_advisory_xact_lock ensures at most one
-- in-progress ClaimBatch updates any (conflict_domain, ckey) at a time with
-- zero blocking wait edges, while disjoint keys in the same batch still claim
-- without rolling back. Carrying priority_ord lets the final SELECT restore
-- exact admission priority order for callers and prefetch buffers. Already-
-- committed sibling holds remain fenced by fact_work_items_reducer_live_lease_uniq
-- (23505) without waiting.
locked_fenced AS MATERIALIZED (
    SELECT locked_keyed.work_item_id, locked_keyed.priority_ord
    FROM (
        SELECT
            locked.work_item_id,
            locked.priority_ord,
            work.conflict_domain,
            COALESCE(work.conflict_key, work.scope_id) AS ckey
        FROM locked
        JOIN fact_work_items AS work
          ON work.work_item_id = locked.work_item_id
        ORDER BY
            work.conflict_domain COLLATE "C" ASC,
            COALESCE(work.conflict_key, work.scope_id) COLLATE "C" ASC,
            locked.work_item_id COLLATE "C" ASC
        OFFSET 0
    ) AS locked_keyed
    WHERE pg_try_advisory_xact_lock(
        hashtextextended(
            'reducer_claim_key:' || length(locked_keyed.conflict_domain)::text || ':' || locked_keyed.conflict_domain || ':' || locked_keyed.ckey,
            0
        )
    )
),
claimed AS (
    UPDATE fact_work_items AS work
    SET status = 'claimed',
        attempt_count = CASE
            WHEN work.status = 'retrying' AND (work.failure_class = 'secrets_iam_endpoint_not_ready' OR work.failure_class = 'kubernetes_correlation_nodes_not_ready' OR work.failure_class = 'kubernetes_topology_nodes_not_ready' OR work.failure_class = 'gcp_relationship_nodes_not_ready' OR work.failure_class = 'ec2_instance_identity_nodes_not_ready' OR work.failure_class = 'aws_relationship_ec2_instance_nodes_not_ready' OR work.failure_class = 'cross_scope_producer_not_ready' OR work.failure_class = 'aws_cloud_runtime_drift_write_superseded' OR work.failure_class = 'aws_cloud_runtime_drift_state_pending' OR work.failure_class = 'supply_chain_impact_write_superseded' OR work.failure_class = 'supply_chain_impact_supports_not_ready' OR work.failure_class = 'supply_chain_impact_catalog_asset_index_not_ready' OR work.failure_class = 'supply_chain_impact_go_evidence_changed' OR work.failure_class = 'supply_chain_impact_fact_write_stopped' OR work.failure_class = 'advisory_group_winners_watermark_not_ready' OR work.failure_class = 'cloud_admission_not_ready' OR work.failure_class = 'value_flow_inputs_not_ready' OR work.failure_class = 'aws_cloud_image_nodes_not_ready' OR work.failure_class = 'cloud_resource_ownership_nodes_not_ready' OR work.failure_class = 'dns_record_nodes_not_ready' OR work.failure_class = 'terraform_state_cloud_nodes_not_ready' OR work.failure_class = 'aws_relationship_nodes_not_ready' OR work.failure_class = 'azure_relationship_nodes_not_ready' OR work.failure_class = 'iam_can_assume_nodes_not_ready' OR work.failure_class = 'iam_can_perform_nodes_not_ready' OR work.failure_class = 'iam_escalation_nodes_not_ready' OR work.failure_class = 'iam_instance_profile_role_nodes_not_ready' OR work.failure_class = 'observability_coverage_nodes_not_ready' OR work.failure_class = 'rds_posture_nodes_not_ready' OR work.failure_class = 'security_group_reachability_nodes_not_ready' OR work.failure_class = 'workload_cloud_relationship_nodes_not_ready' OR work.failure_class = 'workload_cloud_relationship_instances_not_ready' OR work.failure_class = 'iam_can_perform_target_not_ready' OR work.failure_class = 'aws_relationship_target_not_ready' OR work.failure_class = 'ec2_block_device_kms_posture_nodes_not_ready' OR work.failure_class = 'ec2_internet_exposure_nodes_not_ready' OR work.failure_class = 'ec2_uses_profile_nodes_not_ready' OR work.failure_class = 's3_external_principal_grant_nodes_not_ready' OR work.failure_class = 's3_internet_exposure_nodes_not_ready' OR work.failure_class = 's3_logs_to_nodes_not_ready' OR work.failure_class = 'cross_repo_backward_evidence_not_ready' OR work.failure_class = 'completion_wake_lock_contention' OR work.failure_class = 'deployable_unit_correlation_resolution_not_ready' OR work.failure_class = 'deployable_unit_correlation_canonical_nodes_not_ready' OR work.failure_class = 'workload_materialization_resolution_not_ready' OR work.failure_class = 'generation_activation_not_ready' OR work.failure_class = 'workload_materialization_deployment_source_target_not_ready' OR work.failure_class = 'shared_edge_target_not_ready' OR work.failure_class = 'service_catalog_correlation_resolution_not_ready' OR work.failure_class = 'service_catalog_correlation_runtime_not_ready' OR work.failure_class = 'security_alert_reconciliation_impact_not_ready' OR work.failure_class = 'supply_chain_impact_sbom_attachment_not_ready') THEN work.attempt_count
            ELSE work.attempt_count + 1
        END,
        container_image_identity_claim_epoch =
            CASE
                WHEN work.domain = 'container_image_identity'
                    THEN work.container_image_identity_claim_epoch + 1
                ELSE work.container_image_identity_claim_epoch
            END,
        container_image_identity_v2_required =
            CASE
                WHEN work.domain = 'container_image_identity'
                    THEN TRUE
                ELSE work.container_image_identity_v2_required
            END,
        container_image_identity_v2_authorized_status =
            CASE
                WHEN work.domain = 'container_image_identity'
                    THEN 'claimed'
                ELSE work.container_image_identity_v2_authorized_status
            END,
        container_image_identity_v3_required =
            CASE
                WHEN work.domain = 'container_image_identity'
                    THEN TRUE
                ELSE work.container_image_identity_v3_required
            END,
        container_image_identity_v3_authorized_status =
            CASE
                WHEN work.domain = 'container_image_identity'
                    THEN 'claimed'
                ELSE work.container_image_identity_v3_authorized_status
            END,
        lease_owner = $3,
        claim_until = $4,
        last_attempt_at = CASE
            WHEN work.last_attempt_at IS NULL OR work.last_attempt_at < $1 THEN $1
            ELSE work.last_attempt_at + interval '1 microsecond'
        END,
        updated_at = $1
    FROM locked_fenced
    WHERE work.work_item_id = locked_fenced.work_item_id
    RETURNING
        work.work_item_id,
        work.scope_id,
        work.generation_id,
        work.domain,
        work.attempt_count,
        work.container_image_identity_claim_epoch,
        work.created_at,
        COALESCE(work.visible_at, work.created_at) AS available_at,
        COALESCE(work.reopened_at, work.created_at) AS cycle_started_at,
        work.last_attempt_at AS claimed_at,
        -- #11075: the prior verdict's failure evidence rides the claim so a
        -- deferred handler keeps measuring its stale clock from the cycle's
        -- first deferral instead of restarting it on every claim.
        COALESCE(work.failure_class, '') AS failure_class,
        COALESCE(work.failure_message, '') AS failure_message,
        COALESCE(work.failure_details, '') AS failure_details,
        -- #11615: the last requeue reason rides the claim read-only, so the
        -- existing per-item execution log can carry it at zero extra
        -- queries. NULL (never requeued) scans as NULL; the display mapping
        -- lives in telemetry.DisplayRequeueReason.
        work.last_requeue_reason,
        work.payload
)
SELECT
    claimed.work_item_id,
    claimed.scope_id,
    claimed.generation_id,
    claimed.domain,
    claimed.attempt_count,
    claimed.container_image_identity_claim_epoch,
    claimed.created_at,
    claimed.available_at,
    claimed.cycle_started_at,
    claimed.claimed_at,
    claimed.failure_class,
    claimed.failure_message,
    claimed.failure_details,
    claimed.last_requeue_reason,
    claimed.payload
FROM claimed
JOIN locked_fenced
  ON locked_fenced.work_item_id = claimed.work_item_id
ORDER BY locked_fenced.priority_ord ASC
