-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: sharded scope-kind partial unique key on the winners dirty log so a
-- scope activation fans out independently across shards 0..15 while preserving
-- K=1 uniqueness at shard_id = 0. Single statement for CONCURRENTLY build.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_dirty_log_scope_key_uniq
    ON supply_chain_impact_winners_dirty_log (shard_id, scope_id, generation_id)
    WHERE kind = 'scope';
