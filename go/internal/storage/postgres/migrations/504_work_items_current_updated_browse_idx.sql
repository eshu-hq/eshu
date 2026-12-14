-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12264: fleet-browse keyset ordering index on work_items_current so
-- unfiltered GET /api/v0/work-items and cursor continuation walk the index in
-- ORDER BY (updated_at DESC, work_item_key ASC, scope_id ASC, provider ASC,
-- provider_work_item_id ASC) order with zero Seq Scan and zero external sort.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on work_items_current, never blocking
-- concurrent reducer upserts or reads on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS work_items_current_updated_browse_idx
    ON work_items_current (updated_at DESC, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC);
