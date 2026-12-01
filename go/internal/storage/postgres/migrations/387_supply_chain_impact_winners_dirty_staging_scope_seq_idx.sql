-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: partial covering index for staged scope marks so per-shard horizon
-- checks and scope fan-out probe staged scope marks with an Index Only Scan.
-- Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_dirty_staging_scope_seq_idx
    ON supply_chain_impact_winners_dirty_staging (seq)
    INCLUDE (captured_at)
    WHERE kind = 'scope';
