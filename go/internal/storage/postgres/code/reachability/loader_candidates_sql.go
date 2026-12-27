// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

// CompleteRunGateSQL is the predicate that admits an active acceptance run to
// reachability projection only when its code-edge set is provably complete.
// It is the same check the dead-code query's run_gate applies before binding
// incoming edges to the acceptance run (deadCodeIncomingBoundQuery in
// internal/query), written against the loader's aliases: `acceptance` is the
// shared_projection_acceptance row and `generation` its scope_generations row.
// A run passes when:
//
//   - the generation is full (a delta generation carries only changed files);
//   - both reducer materialization work items, code_call_materialization and
//     inheritance_materialization, succeeded and none of them is in any other
//     status (a domain that never ran has emitted no intents);
//   - no code_calls or inheritance_edges intent of the generation for the
//     repository is still pending (migration 108's partial index).
//
// A drift test in internal/query derives the dead-code run_gate from its
// statement and requires it to equal this text after alias mapping, so the
// two gates cannot disagree about which runs are complete.
const CompleteRunGateSQL = `NOT generation.is_delta
      AND EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain = 'code_call_materialization'
            AND work.status = 'succeeded')
      AND EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain = 'inheritance_materialization'
            AND work.status = 'succeeded')
      AND NOT EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain IN ('code_call_materialization', 'inheritance_materialization')
            AND work.status <> 'succeeded')
      AND NOT EXISTS (
          SELECT 1 FROM shared_projection_intents AS pending
          WHERE pending.generation_id = acceptance.generation_id
            AND pending.completed_at IS NULL
            AND pending.repository_id = acceptance.acceptance_unit_id
            AND pending.projection_domain IN ('code_calls', 'inheritance_edges'))`

// ReachabilityRunGateSQL is the reachability loader's completeness predicate:
// the same four reducer-work and zero-pending-intent checks as
// CompleteRunGateSQL, without NOT generation.is_delta so active delta
// generations are admitted and folded against their verified full-generation
// lineage chain in loadDeltaCodeReachabilityEdges, plus an exclusion for
// permanently unresolvable legacy unfenced non-incremental deltas (pre-v2
// deltas with empty commit SHAs and delta_incremental <> 'true') so they never
// re-poll forever. CompleteRunGateSQL stays byte-for-byte unchanged for
// eshu-api's single-generation legacy incoming dead-code drift parity.
const ReachabilityRunGateSQL = `EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain = 'code_call_materialization'
            AND work.status = 'succeeded')
      AND EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain = 'inheritance_materialization'
            AND work.status = 'succeeded')
      AND NOT EXISTS (
          SELECT 1 FROM fact_work_items AS work
          WHERE work.scope_id = acceptance.scope_id
            AND work.generation_id = acceptance.generation_id
            AND work.stage = 'reducer'
            AND work.domain IN ('code_call_materialization', 'inheritance_materialization')
            AND work.status <> 'succeeded')
      AND NOT EXISTS (
          SELECT 1 FROM shared_projection_intents AS pending
          WHERE pending.generation_id = acceptance.generation_id
            AND pending.completed_at IS NULL
            AND pending.repository_id = acceptance.acceptance_unit_id
            AND pending.projection_domain IN ('code_calls', 'inheritance_edges'))
      AND NOT (
          generation.is_delta
          AND coalesce(generation.payload->>'delta_incremental', '') <> 'true'
          AND coalesce(nullif(btrim(generation.delta_union_base_commit_sha), ''), nullif(btrim(generation.delta_baseline_commit_sha), ''), '') = ''
      )`

// pendingCodeReachabilityCandidatesCTESQL is the shared ready + candidate CTE
// prefix used by both the initial candidate query and its keyset continuation.
const pendingCodeReachabilityCandidatesCTESQL = `
WITH ready AS MATERIALIZED (
    SELECT acceptance.scope_id,
           acceptance.acceptance_unit_id,
           acceptance.source_run_id,
           acceptance.generation_id,
           generation.is_delta
    FROM shared_projection_acceptance AS acceptance
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = acceptance.scope_id
     AND scope.active_generation_id = acceptance.generation_id
    JOIN scope_generations AS generation
      ON generation.generation_id = acceptance.generation_id
     AND generation.status = 'active'
    WHERE ` + ReachabilityRunGateSQL + `
), candidate AS (
    SELECT ready.scope_id,
           ready.acceptance_unit_id AS repository_id,
           ready.source_run_id,
           ready.generation_id,
           ready.is_delta,
           latest.completed_at,
           watermark.updated_at AS reach_updated_at,
           watermark.verdict_schema_epoch AS reach_verdict_epoch
    FROM ready
    CROSS JOIN LATERAL (
        SELECT max(per_domain.completed_at) AS completed_at
        FROM (
            SELECT max(intent.completed_at) AS completed_at
            FROM shared_projection_intents AS intent
            WHERE intent.scope_id = ready.scope_id
              AND intent.acceptance_unit_id = ready.acceptance_unit_id
              AND intent.source_run_id = ready.source_run_id
              AND intent.generation_id = ready.generation_id
              AND intent.projection_domain = 'code_calls'
              AND intent.completed_at IS NOT NULL
            UNION ALL
            SELECT max(intent.completed_at) AS completed_at
            FROM shared_projection_intents AS intent
            WHERE intent.scope_id = ready.scope_id
              AND intent.acceptance_unit_id = ready.acceptance_unit_id
              AND intent.source_run_id = ready.source_run_id
              AND intent.generation_id = ready.generation_id
              AND intent.projection_domain = 'inheritance_edges'
              AND intent.completed_at IS NOT NULL
        ) AS per_domain
    ) AS latest
    LEFT JOIN code_reachability_repository_watermarks AS watermark
      ON watermark.scope_id = ready.scope_id
     AND watermark.generation_id = ready.generation_id
     AND watermark.repository_id = ready.acceptance_unit_id
    WHERE latest.completed_at IS NOT NULL
)
`

// listPendingCodeReachabilityInputsSQL selects the bounded batch of active
// acceptance runs whose reachability is missing, older than their newest
// completed code-edge intent, or stamped under an older verdict-schema epoch
// ($2), ordered completed_at ASC, repository_id ASC, limited to $1.
//
// Shape (#7547): the `ready` CTE first narrows acceptance rows to active,
// complete runs (ReachabilityRunGateSQL); then one LATERAL max(completed_at)
// per ready run reads its completed intents, and the watermark is joined once
// per run.
//
// Probe (#12926): the LATERAL takes one max(completed_at) per traversed
// domain, each with projection_domain equality, and the max of the two. With
// every key of shared_projection_intents_acceptance_completed_idx bound by
// equality the planner rewrites each arm's max() into a backward LIMIT-1
// index-only probe (an InitPlan reading one index tip per domain), where the
// #7547 IN-list max() walked every completed code-edge intent of the run.
// That rewrite is cost-based: migration 522's dependency statistics keep the
// per-run estimate realistic (on the #12926 fixture, 0.59 for the tip
// against 39.89 for the next path), where without them the run-key
// selectivity product collapses to rows=1, the tip and the
// acceptance_lookup_idx heap walk tie, and the QA environment took the heap walk. The
// outer max() ignores a domain with no completed intent, so the result
// equals max(completed_at) over both domains, NULL when neither has one.
// The arms stay inside the aggregate LATERAL so each runs once per ready
// run; a GREATEST of two scalar subqueries is flattened into the candidate
// and evaluated again in its WHERE, the outer filter, and the ORDER BY. The pre-#7547 statement joined every completed intent row to the
// watermark and grouped afterwards, which on the QA replica meant ~497k intent
// rows, a per-row watermark probe, and a 112 MB external sort every poll. The
// row set for complete runs is unchanged: shared_projection_acceptance is
// unique per (scope_id, acceptance_unit_id, source_run_id) and the watermark
// per (scope_id, generation_id, repository_id), so the old GROUP BY and max()
// over the watermark collapsed nothing the per-run form does not.
const listPendingCodeReachabilityInputsSQL = pendingCodeReachabilityCandidatesCTESQL + `SELECT scope_id, repository_id, source_run_id, generation_id, completed_at, is_delta
FROM candidate
WHERE reach_updated_at IS NULL
   OR completed_at > reach_updated_at
   OR coalesce(reach_verdict_epoch, 0) < $2
ORDER BY completed_at ASC, repository_id ASC
LIMIT $1
`

// listPendingCodeReachabilityInputsAfterSQL is the keyset continuation of
// listPendingCodeReachabilityInputsSQL used only when a page contains refused
// delta candidates so older base_unavailable repositories cannot starve newer
// healthy full or delta repositories.
const listPendingCodeReachabilityInputsAfterSQL = pendingCodeReachabilityCandidatesCTESQL + `SELECT scope_id, repository_id, source_run_id, generation_id, completed_at, is_delta
FROM candidate
WHERE (
    reach_updated_at IS NULL
    OR completed_at > reach_updated_at
    OR coalesce(reach_verdict_epoch, 0) < $2
)
  AND (completed_at, repository_id) > ($3, $4)
ORDER BY completed_at ASC, repository_id ASC
LIMIT $1
`

// codeReachabilityIntentCursorSQL is the #10870 idle-probe statement: one
// per-domain newest completed_at over the traversed code-edge intent domains.
// Each scalar subquery is an Index Only Scan Backward with LIMIT 1 on the
// existing shared_projection_intents_pending_idx
// ((projection_domain, completed_at, created_at)), so an idle cycle costs
// two index-tip probes and no table heap beyond visibility-map misses —
// O(1) in the number of ready runs, unlike the full candidate query above.
// The statement takes no bind parameters: the domains are the same literals
// CompleteRunGateSQL admits, and a parameter would only risk a different
// generic plan for an identical shape.
const codeReachabilityIntentCursorSQL = `SELECT (
  SELECT completed_at FROM shared_projection_intents
  WHERE projection_domain = 'code_calls' AND completed_at IS NOT NULL
  ORDER BY completed_at DESC LIMIT 1
) AS code_calls_max,
(
  SELECT completed_at FROM shared_projection_intents
  WHERE projection_domain = 'inheritance_edges' AND completed_at IS NOT NULL
  ORDER BY completed_at DESC LIMIT 1
) AS inheritance_edges_max`
