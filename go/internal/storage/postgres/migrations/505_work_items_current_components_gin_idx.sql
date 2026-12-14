-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12264: GIN index on work_items_current.components so GET /api/v0/work-items
-- filtered by component (components @> ARRAY[$1]::text[]) uses a bitmap index
-- scan instead of scanning the whole table.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on work_items_current, never blocking
-- concurrent reducer upserts or reads on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS work_items_current_components_gin_idx
    ON work_items_current USING GIN (components);
