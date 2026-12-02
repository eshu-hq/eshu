-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: retire fact_records_supply_chain_impact_group_members_idx.
--
-- Migration 358 permanently stopped reducer_supply_chain_impact_finding writes
-- to fact_records, and #11197 moved the holder fan-out advisory_group_members
-- GIN arm to supply_chain_impact_finding_supports_members_idx (migration 341).
-- This legacy fact_records GIN index has zero production scans post-358.
--
-- CONCURRENTLY so the drop never blocks writers on a populated deployment.
-- IF EXISTS so fresh and already-dropped databases converge identically. Keep
-- this the lone statement in the file so the migration coordinator runs it
-- outside a transaction (coordination.IsSoleConcurrentIndexStatement).
-- Migration 289 stays byte-identical per #7002 (recorded in
-- replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_supply_chain_impact_group_members_idx;
