-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: per-shard captured_at index endpoint for exact sharded staging
-- residual minimum reads. Non-unique so concurrent staging inserts take no
-- conflict arbiter. Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_dirty_staging_shard_captured_at_idx
    ON supply_chain_impact_winners_dirty_staging (shard_id, captured_at)
    WHERE kind = 'fact';
