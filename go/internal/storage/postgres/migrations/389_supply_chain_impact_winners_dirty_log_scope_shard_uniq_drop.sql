-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: guarded drop of the pre-sharding (scope_id, generation_id) partial
-- unique index (migration 306) so migration 390 can recreate it on
-- (shard_id, scope_id, generation_id). The guard fires once on databases still
-- holding the 2-column definition and is a no-op on every replay once 390 has
-- run, matching the #6475/#7728 replay-guarded redefinition contract.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_catalog.pg_indexes
        WHERE schemaname = current_schema()
          AND tablename = 'supply_chain_impact_winners_dirty_log'
          AND indexname = 'supply_chain_impact_winners_dirty_log_scope_key_uniq'
          AND indexdef NOT LIKE '%shard_id%'
    ) THEN
        DROP INDEX supply_chain_impact_winners_dirty_log_scope_key_uniq;
    END IF;
END;
$$;
