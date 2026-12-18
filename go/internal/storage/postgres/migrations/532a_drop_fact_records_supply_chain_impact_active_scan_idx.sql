-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Stage 5 of Epic #11935): retire
-- fact_records_supply_chain_impact_active_scan_idx.
--
-- Migration 003 created this partial btree on (scope_id, generation_id,
-- fact_id ASC) for reducer_supply_chain_impact_finding, and migration 524
-- cloned it leaf-locally onto fact_records_reducer_derived. Writes to
-- reducer_supply_chain_impact_finding on fact_records have been stopped since
-- migration 358 and all readers moved to supply_chain_impact_finding_supports
-- and supply_chain_impact_canonical_winners.
--
-- CONCURRENTLY so the drop never blocks concurrent DML on
-- fact_records_reducer_derived. IF EXISTS so fresh and already-dropped
-- databases converge identically. Keep this the lone statement in the file so
-- the migration coordinator runs it outside a transaction
-- (coordination.IsSoleConcurrentIndexStatement). Migration 003 stays
-- byte-identical per #7002 (recorded in replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_supply_chain_impact_active_scan_idx;
