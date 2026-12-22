-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
--
-- #11941: partial B-tree index on fact_work_items for the reducer batch
-- claim's active_reducer_work scan (reducerClaimActiveReducerWorkCTE),
-- which filters stage = 'reducer', status IN ('pending', 'retrying',
-- 'claimed', 'running'), visible_at, and an optional domain lane. On a
-- live table where ~97.5% of rows are terminal, that scan walked the
-- non-partial stage/domain/status and status indexes, burning thousands
-- of shared buffer hits in bloated B-tree leaves even on an empty lane.
-- The partial predicate matches the active status set verbatim, so the
-- index holds only claim-eligible rows; (domain, status, visible_at)
-- serves both the lane-filtered and all-domain forms.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on fact_work_items, never
-- blocking concurrent claims, heartbeats, or acknowledgements.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_reducer_active_claim_idx
    ON fact_work_items (domain, status, visible_at)
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running');
