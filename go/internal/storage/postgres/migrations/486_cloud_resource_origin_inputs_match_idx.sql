-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12444: per-leg match-key probe index for the origin LATERAL joins, ordered
-- for the newest-wins (observed_at DESC, fact_id DESC) identity pick.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS cloud_resource_origin_inputs_match_idx
    ON cloud_resource_origin_inputs (leg, match_key, observed_at DESC, fact_id DESC)
    INCLUDE (scope_id, generation_id, management_origin, config_repo_id, is_tombstone);
