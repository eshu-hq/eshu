-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Stage 5 of Epic #11935): retire
-- fact_records_supply_chain_impact_winners_keyed_idx.
--
-- Migration 291 created this partial btree for reducer_supply_chain_impact_finding
-- keyed winners resweep probes, and migration 524 cloned it leaf-locally onto
-- fact_records_reducer_derived. Writes to reducer_supply_chain_impact_finding
-- on fact_records have been stopped since migration 358 and keyed winners
-- probes now read supply_chain_impact_finding_supports via migrations 354/366.
--
-- CONCURRENTLY so the drop never blocks concurrent DML on
-- fact_records_reducer_derived. IF EXISTS so fresh and already-dropped
-- databases converge identically. Keep this the lone statement in the file so
-- the migration coordinator runs it outside a transaction
-- (coordination.IsSoleConcurrentIndexStatement). Migration 291 stays
-- byte-identical per #7002 (recorded in replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_supply_chain_impact_winners_keyed_idx;
