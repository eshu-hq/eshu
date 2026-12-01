-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: per-shard seq ordering index for sharded staging collapse and
-- bounded head walks over fact marks. Non-unique so concurrent staging inserts
-- never wait on a conflict arbiter. Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_dirty_staging_shard_seq_idx
    ON supply_chain_impact_winners_dirty_staging (shard_id, seq)
    WHERE kind = 'fact';
