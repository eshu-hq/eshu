-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- 539_drop_supply_chain_impact_supports_covering_winner_idx.sql (#12366):
-- drops migration 366's covering winner index now that migration 538's v2
-- index carries the KEV-first ranking order. Adjacent net-zero replacement
-- (the 449 -> 450 precedent): the v2 build lands first, so the TOP-1 probe
-- always has a covering index, and migration 366 stays byte-immutable.
--
-- CONCURRENTLY, so the drop does not block impact writers. Single statement: a
-- concurrent drop cannot run inside a transaction block.
DROP INDEX CONCURRENTLY IF EXISTS supply_chain_impact_finding_supports_covering_winner_idx;
