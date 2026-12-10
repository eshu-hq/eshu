-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12444: partial managed-origin index for the applied/declared candidate
-- CTEs that seed candidate_owners from identity origin evidence.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS cloud_resource_origin_inputs_managed_idx
    ON cloud_resource_origin_inputs (leg, management_origin, match_key)
    WHERE management_origin IN ('applied', 'declared');
