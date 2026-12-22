-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
--
-- #11941: partial B-tree index on fact_work_items for the reducer batch
-- claim's live_fence_keys scan (reducerClaimLiveFenceKeysCTE), which
-- reads every reducer row in status IN ('claimed', 'running') once per
-- claim regardless of claim_until. That set is tiny (tens of rows), but
-- the scan walked the non-partial status index over the whole table
-- history, burning thousands of shared buffer hits per claim. The
-- partial predicate matches the fence membership verbatim -- the same
-- membership as fact_work_items_reducer_live_lease_uniq -- so this
-- index holds only live leases and the fence scan touches only them.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on fact_work_items, never
-- blocking concurrent claims, heartbeats, or acknowledgements.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_reducer_live_fence_idx
    ON fact_work_items (status)
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running');
