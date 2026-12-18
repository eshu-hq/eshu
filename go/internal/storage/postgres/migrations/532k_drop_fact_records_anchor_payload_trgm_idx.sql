-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Stage 5 of Epic #11935): defensive drop of the pre-524 unsplit
-- catalog name fact_records_anchor_payload_trgm_idx (migrations 360/406).
--
-- Post-524 databases split this index into the leaf-local code and cloud_infra
-- indexes retired by migrations 532i and 532j, making this IF EXISTS drop an
-- instant no-op on partitioned schemas while ensuring any pre-524 unsplit
-- catalog name cannot survive.
--
-- CONCURRENTLY so the drop never blocks concurrent DML. IF EXISTS so fresh and
-- already-dropped databases converge identically. Keep this the lone statement
-- in the file so the migration coordinator runs it outside a transaction
-- (coordination.IsSoleConcurrentIndexStatement). Migration 360 stays
-- byte-identical per #7002 (recorded in replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_anchor_payload_trgm_idx;
