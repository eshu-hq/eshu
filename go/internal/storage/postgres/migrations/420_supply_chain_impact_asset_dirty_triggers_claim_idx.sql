-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 2A: concurrent index supporting multi-worker lease claim and
-- lease-expiry takeover on supply_chain_impact_asset_dirty_triggers
-- (WHERE claim_until IS NULL OR claim_until <= $now ORDER BY updated_at ASC,
-- asset_scope_id ASC). Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_asset_dirty_triggers_claim_idx
    ON supply_chain_impact_asset_dirty_triggers (claim_until, updated_at ASC, asset_scope_id ASC);
