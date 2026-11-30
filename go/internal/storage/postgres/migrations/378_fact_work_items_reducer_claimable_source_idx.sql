-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Partial claimable-source index backing sourceClaimableSignalQuery and
-- boundedSourceSignalQuery (#11512, follow-on to #10882).
--
-- fact_work_items_reducer_source_claim_idx covers every reducer row regardless
-- of status and leads with (source_expr, domain, status, ...). Because the
-- backpressure consults filter on status IN ('pending', 'retrying') without a
-- domain predicate, historical 'succeeded' rows bloat that index and force
-- either broad scans across succeeded history or per-scope nested loops.
--
-- Scoping the index predicate to stage = 'reducer' AND status IN ('pending',
-- 'retrying') excludes terminal rows completely so the index tracks only live
-- claimable backlog. Terminal status transitions ('succeeded', 'dead_letter',
-- 'failed') leave the partial index without adding new entries.
--
-- Single statement: CONCURRENTLY cannot run inside a transaction block
-- (coordination.IsSoleConcurrentIndexStatement runs this file in autocommit
-- with lock_timeout disabled per #7004).
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_reducer_claimable_source_idx
    ON fact_work_items (
        COALESCE(NULLIF(BTRIM(payload->>'source_system'), ''), 'unknown'),
        visible_at,
        work_item_id
    )
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying');
