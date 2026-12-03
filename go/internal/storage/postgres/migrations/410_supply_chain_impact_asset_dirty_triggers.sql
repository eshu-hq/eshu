-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: coalesced per-asset dirty-trigger queue with monotonic
-- dirty_version for CAS completion, ordered oldest-first by
-- (updated_at ASC, asset_scope_id ASC).
CREATE TABLE IF NOT EXISTS supply_chain_impact_asset_dirty_triggers (
    asset_scope_id  TEXT PRIMARY KEY,
    dirty_version   BIGINT NOT NULL DEFAULT 1,
    trigger_reason  TEXT NOT NULL DEFAULT '',
    source_scope_id TEXT NOT NULL DEFAULT '',
    enqueued_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    coalesced_count BIGINT NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS supply_chain_impact_asset_dirty_triggers_updated_idx
    ON supply_chain_impact_asset_dirty_triggers (updated_at ASC, asset_scope_id ASC);
