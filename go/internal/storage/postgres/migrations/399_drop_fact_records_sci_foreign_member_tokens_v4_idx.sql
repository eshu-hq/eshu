-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: retire fact_records_sci_foreign_member_tokens_v4_idx.
--
-- Migration 358 permanently stopped reducer_supply_chain_impact_finding writes
-- to fact_records, and holder key-range fan-out now reads
-- supply_chain_impact_finding_supports_tokens_idx (migration 342). The frozen
-- eshu_sci_foreign_member_tokens_v4 SQL function (migration 336) stays intact
-- because supply_chain_impact_finding_supports_tokens_idx indexes it; only
-- this legacy fact_records GIN index is retired.
--
-- CONCURRENTLY so the drop never blocks writers on a populated deployment.
-- IF EXISTS so fresh and already-dropped databases converge identically. Keep
-- this the lone statement in the file so the migration coordinator runs it
-- outside a transaction (coordination.IsSoleConcurrentIndexStatement).
-- Migration 337 stays byte-identical per #7002 (recorded in
-- replayRebuiltIndexNames).
DROP INDEX CONCURRENTLY IF EXISTS fact_records_sci_foreign_member_tokens_v4_idx;
