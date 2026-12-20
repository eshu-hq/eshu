// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// Batch-claim step-1 precomputed gate CTEs (#10565).
//
// The batch claim's `base` CTE used to evaluate every admission gate as a
// correlated per-row SubPlan: the readiness NOT EXISTS, the projector-drain
// NOT EXISTS, and four semantic count / NOT EXISTS subqueries. Each claim
// materialized every live reducer row and re-ran those gates once per row,
// which cost ~1.9 s on a 22k-row fixture (base alone ~1.25 s) and ~3.95 s
// per claim in production. The cost is the presence of per-row subplans,
// not any single predicate: disabling all three gate expressions drops base
// to ~120 ms.
//
// This file computes the consolidated batch-claim gate and scan CTEs once per
// claim as materialized sets (#10565 step 1, #11941 Wave 11B-PR1):
//
//   - live_fence_keys (#10630 step 2, #11916, #11941): single global scan of
//     all claimed/running reducer rows regardless of claim_until, projecting
//     only narrow columns (work_item_id, domain, conflict_domain, ckey,
//     claim_until, reducer_source_system) to feed both expired-aware conflict
//     fencing (`source_heads`, `candidate`) and live inflight counts
//     (`reducer_source_inflight`, `reducer_domain_inflight`).
//   - active_reducer_work: single narrow scan of claim-eligible active reducer
//     rows, declared ahead of the stale gate so stale_gate_rows and base both
//     read it instead of re-scanning fact_work_items. Readiness joins in base
//     against this scan, so no separate missing set re-scans the active rows.
//     Its work_item_id and ckey projections are single-detoasted by
//     empty-string concatenation (#11941 Pivot 1d, mirrored in
//     live_fence_keys): a TOAST pointer copied into the materialized
//     tuplestore would otherwise re-fetch pg_toast on every comparison in the
//     downstream reps_ranked/reps sorts and the source_heads DISTINCT ON, an
//     O(N log N) re-fetch storm on backlogs whose ids outgrow a page.
//     scope_id stays plain because it is never sorted or partitioned and is
//     dropped after base's readiness joins, avoiding unnecessary tuplestore
//     inflation past work_mem.
//
// Everything downstream of the fence (lock tail, claimed UPDATE) is
// byte-identical, so the fairness contract (#3385 interleave, #8024
// idle-domain boost, search-doc last) and the EvalPlanQual `locked`
// recheck (invariant I5) are untouched. The stale-generation fence is
// its own precompute (#10863, reducer_claim_stale_gate_sql.go), composed
// ahead of this chain by the claim and the funnel census.
//
// The NornicDB projector-drain and semantic-cap precomputes
// (projector_live_scopes, semantic_scalars, semantic_ranked) were deleted in
// #12918: Neo4j is the canonical graph backend and NornicDB is not supported
// for deployment, so those gates could never fire in a supported install.
// TestClaimBatchBaseExcludesLiveLeases still pins the base lease filter the
// fence equivalence rests on.

// reducerClaimActiveReducerWorkCTE scans claim-eligible active reducer rows
// once per claim (#11941 Wave 11B-PR1) and projects only the narrow columns
// consumed by the stale gate and base. The synthesized payload carries just
// the keys those consumers probe, so large raw payloads are not materialized
// in the tuplestore: entity_key and reason for readiness (preserving the
// #12876 observability-only exemption), plus the #10060 fan-out-debt spare
// keys for the stale gate. The spare only tests the trigger text, whether
// fanout owed reads 'true', and whether the remaining array is non-empty,
// so the holder list collapses to a one-element placeholder array and the
// spare predicate stays byte-identical downstream. Only
// supply_chain_impact rows can reach the spare, and that domain is not
// readiness-gated, so the payload synthesis splits by domain: impact rows
// carry just the three spare keys (non-emptiness via the spare's own
// jsonb_typeof and jsonb_array_length test, because a first-element probe
// returns the scalar itself for non-array JSON), and every other row
// carries just entity_key and reason. Each payload probe detoasts the
// raw jsonb, so probing only the keys the row's domain can consume keeps
// this scan at its pre-cleanup cost. The claim and funnel
// declare this CTE ahead of reducerClaimStaleGateCTEs so stale_gate_rows
// reads it under status IN ('pending', 'retrying') instead of re-scanning
// fact_work_items and detoasting raw payload across the whole backlog: the
// stale set only ever fences rows base could hand out, and every such row
// is in this scan by construction. Stale-generation exclusion stays in
// `base`.
//
// Pivot 1d single-detoast: appending an empty string to work_item_id and
// COALESCE(conflict_key, scope_id) forces one inline detoast per active row
// as it lands in this materialized tuplestore. The plain projections copied
// out-of-line TOAST pointers (live work_item_id values reach 3,741 bytes)
// into the tuplestore, so every later comparison — the w_fairsame window sort
// and fair-rank window in reps_ranked/reps and the source_heads DISTINCT ON,
// all ordering or partitioning by ckey and work_item_id — paid a pg_toast
// fetch per comparison. scope_id stays plain because it is only probed in
// stale_gate_rows and base's readiness joins (never sorted or partitioned)
// and is omitted from base's projection so downstream tuplestores do not
// duplicate a long scope_id alongside ckey and spill past work_mem. The
// concatenation is value-identical because neither column can be NULL:
// work_item_id is the primary key and scope_id is NOT NULL
// (005_fact_work_items.sql), so COALESCE(conflict_key, scope_id) is NOT NULL
// either. No index-only scan is lost: this scan already detoasts payload per
// row for its probes. Measured live (2026-12-20, 783 active reducer rows):
// all-domain claims 338.9 ms -> 171.5 ms with 198,522 -> 41,569 shared hits,
// the vuln-impact lane 262.8 ms -> 147.9 ms with 167,030 -> 37,450 shared
// hits.
func reducerClaimActiveReducerWorkCTE() string {
	return `active_reducer_work AS MATERIALIZED (
    SELECT
        (work_item_id || '') AS work_item_id,
        stage,
        domain,
        scope_id,
        generation_id,
        conflict_domain,
        (COALESCE(conflict_key, scope_id) || '') AS ckey,
        updated_at,
        status,
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown') AS reducer_source_system,
        CASE WHEN domain = '` + string(reducercontract.DomainSupplyChainImpact) + `' THEN
            jsonb_build_object(
                '` + supplychaincore.PayloadKeyTrigger + `', payload->>'` + supplychaincore.PayloadKeyTrigger + `',
                '` + supplychaincore.PayloadKeyFanOutOwed + `', payload->>'` + supplychaincore.PayloadKeyFanOutOwed + `',
                '` + supplychaincore.PayloadKeyFanOutRemaining + `', CASE
                    WHEN status IN ('pending', 'retrying')
                     AND jsonb_typeof(payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') = 'array'
                     AND jsonb_array_length(payload->'` + supplychaincore.PayloadKeyFanOutRemaining + `') > 0
                    THEN '["owed"]'::jsonb ELSE '[]'::jsonb END)
        ELSE
            jsonb_build_object('entity_key', payload->>'entity_key', 'reason', payload->>'reason')
        END AS payload
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      -- #6828: visibility runs on the clock that stamped the row: the $1
      -- arm covers app-stamped retry rows and simulated clocks, the pending
      -- arm covers trigger-stamped reopened rows on the database clock.
      AND (visible_at IS NULL OR visible_at <= $1 OR (status = 'pending' AND visible_at <= clock_timestamp()))
      AND (claim_until IS NULL OR claim_until <= $1)
      AND ($2::text[] IS NULL OR domain = ANY($2::text[]))
)`
}

// reducerClaimLiveFenceKeysCTE renders the once-per-claim conflict-key lease
// fence set (#10630 step 2, #11916). reps_ranked derives not_live_fenced from
// this set once, and `source_heads` and `candidate` read that boolean instead
// of running the #4137 correlated NOT EXISTS probe (one fact_work_items index
// probe per representative, ~5.2k/claim and 95%+ of claim time on the live
// backlog per probe B) for every representative row.
//
// Membership matches the partial unique index
// fact_work_items_reducer_live_lease_uniq verbatim: ANY reducer row in status IN ('claimed',
// 'running') — regardless of claim_until — occupies its
// (conflict_domain, COALESCE(conflict_key, scope_id)) slot in the unique
// index (#11916). Filtering by claim_until > $1 previously excluded expired
// claimed/running holders that left reps_ranked (e.g., failing readiness_ok
// or outside the $2 domain filter), letting a pending sibling on the same key
// enter candidate and trip SQLSTATE 23505 on the batch UPDATE, rolling back
// every unrelated row in the batch. Carrying work_item_id lets reps_ranked
// treat a sole holder that is the row itself as unfenced, so a ready expired
// holder still reclaims itself cleanly while fencing every other sibling.
//
// AS MATERIALIZED is load-bearing: without it the planner inlines the set
// under the anti-join and replays the scan per candidate row — the exact
// per-row shape this removes (the same marker the #10863 stale gate CTEs
// carry for the same reason).
//
// The set is intentionally GLOBAL across claim domains: it carries no $2
// domain predicate, and none must ever be added (#10935). The fence keys on
// (conflict_domain, ckey), not domain, so a holder in one deployment must
// fence a candidate sharing that key in another — that cross-domain exclusion
// is the fence's purpose.
//
// work_item_id and ckey carry the same Pivot 1d single-detoast as
// active_reducer_work: reps_ranked groups this set by (conflict_domain,
// ckey) with min(work_item_id) and joins it to every base row, so a
// TOASTed holder key would otherwise re-fetch pg_toast per group/sort
// comparison here too. The holder set is small next to the active
// backlog, so this costs one detoast per live lease; both columns are
// NOT NULL for the same schema reason, so the concatenation stays value-identical.
func reducerClaimLiveFenceKeysCTE() string {
	return `live_fence_keys AS MATERIALIZED (
    SELECT
        (work_item_id || '') AS work_item_id,
        domain,
        conflict_domain,
        (COALESCE(conflict_key, scope_id) || '') AS ckey,
        claim_until,
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown') AS reducer_source_system
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
)`
}
