-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: per-shard oldest-first admission and residual index on the versioned
-- winners dirty log. Serves WHERE shard_id = $1 ORDER BY captured_at, seq
-- LIMIT $2 and per-shard min(captured_at) / count(*) without scanning other
-- shards. Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_dirty_log_shard_captured_seq_idx
    ON supply_chain_impact_winners_dirty_log (shard_id, captured_at, seq);
