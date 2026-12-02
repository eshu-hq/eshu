-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: retire fact_records_supply_chain_impact_finding_id_idx.
--
-- Migration 358 permanently stopped reducer_supply_chain_impact_finding writes
-- to fact_records; public finding_id explain lookups now read
-- supply_chain_impact_finding_supports (migrations 338/370). This legacy
-- fact_records index has zero production scans while
-- fact_records_supply_chain_impact_active_scan_idx stays intact.
--
-- CONCURRENTLY so the drop never blocks writers on a populated deployment.
-- IF EXISTS so fresh and already-dropped databases converge identically. Keep
-- this the lone statement in the file so the migration coordinator runs it
-- outside a transaction (coordination.IsSoleConcurrentIndexStatement).
-- Migration 084 stays byte-identical per #7002 (recorded in
-- replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_supply_chain_impact_finding_id_idx;
