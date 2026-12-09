-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12419: sparse partial index on graph_node_owner for owner rows stamped with
-- management_origin in ('applied', 'declared'), so candidate collection for
-- management_origin=applied|declared never falls back to a sequential scan of
-- graph_node_owner.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_managed_origin_idx
    ON graph_node_owner ((winning_row->>'management_origin'), uid)
    WHERE winning_row->>'resource_type' IS NOT NULL
      AND winning_row->>'management_origin' IN ('applied', 'declared');
