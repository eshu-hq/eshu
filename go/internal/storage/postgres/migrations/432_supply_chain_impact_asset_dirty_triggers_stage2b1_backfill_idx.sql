-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
-- NO_TRANSACTION

-- #11943 Stage 2B-1: partial btree backing Stage 2B-1 backfill completion and
-- cutover-readiness probes against supply_chain_impact_asset_dirty_triggers
-- (WHERE trigger_reason = 'stage2b1_backfill') without scanning unrelated
-- advisory/manifest rows. Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx
    ON supply_chain_impact_asset_dirty_triggers (asset_scope_id)
    WHERE trigger_reason = 'stage2b1_backfill';
