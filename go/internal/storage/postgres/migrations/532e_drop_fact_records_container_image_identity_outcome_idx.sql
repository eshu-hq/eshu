-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Stage 5 of Epic #11935): retire
-- fact_records_container_image_identity_outcome_idx.
--
-- Migration 003 created this partial btree on ((payload->>'outcome'),
-- fact_id ASC, generation_id) for reducer_container_image_identity, and
-- migration 524 cloned it leaf-locally onto fact_records_reducer_derived.
-- Writes to reducer_container_image_identity on fact_records have been stopped
-- since migration 092/513 and all reads use container_image_identity_supports.
--
-- CONCURRENTLY so the drop never blocks concurrent DML on
-- fact_records_reducer_derived. IF EXISTS so fresh and already-dropped
-- databases converge identically. Keep this the lone statement in the file so
-- the migration coordinator runs it outside a transaction
-- (coordination.IsSoleConcurrentIndexStatement). Migration 003 stays
-- byte-identical per #7002 (recorded in replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_container_image_identity_outcome_idx;
