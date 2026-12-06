-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: retire fact_records_container_image_identity_repository_idx.
--
-- Migration 003 created this btree index on ((payload->>'repository_id'),
-- fact_id ASC, generation_id) for reducer_container_image_identity.
-- Container-image identity reads moved to container_image_identity_supports
-- and container_image_identity_supports_repository_idx (migrations 092+ and
-- 424), leaving this legacy fact_records index with zero production scans on
-- QA primary and standby (8 kB).
--
-- CONCURRENTLY so the drop never blocks writers on a populated deployment.
-- IF EXISTS so fresh and already-dropped databases converge identically. Keep
-- this the lone statement in the file so the migration coordinator runs it
-- outside a transaction (coordination.IsSoleConcurrentIndexStatement).
-- Migration 003 stays byte-identical per #7002 (recorded in
-- replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_container_image_identity_repository_idx;
