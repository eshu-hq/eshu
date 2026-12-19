-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Stage 5 of Epic #11935): retire
-- fact_records_container_image_identity_legacy_cleanup_idx.
--
-- Migration 088 created this partial btree on (scope_id, generation_id,
-- fact_id) for non-image_ref_v2 reducer_container_image_identity rows, and
-- migration 524 cloned it leaf-locally onto fact_records_reducer_derived.
-- Writes to reducer_container_image_identity on fact_records have been stopped
-- since migration 092/513 and legacy cleanup is complete.
--
-- CONCURRENTLY so the drop never blocks concurrent DML on
-- fact_records_reducer_derived. IF EXISTS so fresh and already-dropped
-- databases converge identically. Keep this the lone statement in the file so
-- the migration coordinator runs it outside a transaction
-- (coordination.IsSoleConcurrentIndexStatement). Migration 088 stays
-- byte-identical per #7002 (recorded in replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_container_image_identity_legacy_cleanup_idx;
