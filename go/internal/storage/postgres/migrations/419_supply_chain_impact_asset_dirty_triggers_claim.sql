-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 2A: add claim lease columns to
-- supply_chain_impact_asset_dirty_triggers for multi-worker FOR UPDATE SKIP
-- LOCKED consumption. Sole ALTER TABLE DDL statement (catalog-only nullable
-- columns, zero table rewrite); supporting claim index is built concurrently
-- in migration 420.
ALTER TABLE supply_chain_impact_asset_dirty_triggers
    ADD COLUMN IF NOT EXISTS claim_owner TEXT,
    ADD COLUMN IF NOT EXISTS claim_until TIMESTAMPTZ;
