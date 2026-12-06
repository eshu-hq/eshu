-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 2B-1: normalized active asset dependency and CPE key indexes.
-- Both tables FK ingestion_scopes(scope_id) ON DELETE CASCADE (Census
-- Disposition "3") and deliberately NEVER FK scope_generations(generation_id)
-- so generation_retention 2d pruning of G1 never cascade-deletes unchanged keys
-- active in G2.
CREATE TABLE IF NOT EXISTS asset_dependency_keys (
    asset_scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id  TEXT NOT NULL DEFAULT '',
    key_kind       TEXT NOT NULL,
    ecosystem      TEXT NOT NULL DEFAULT '',
    lookup_key     TEXT NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (asset_scope_id, key_kind, ecosystem, lookup_key)
);

CREATE INDEX IF NOT EXISTS asset_dependency_keys_lookup_idx
    ON asset_dependency_keys (key_kind, ecosystem, lookup_key, asset_scope_id);

CREATE TABLE IF NOT EXISTS asset_cpe_keys (
    asset_scope_id  TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id   TEXT NOT NULL DEFAULT '',
    cpe_product_key TEXT NOT NULL,
    cpe             TEXT NOT NULL DEFAULT '',
    version         TEXT NOT NULL DEFAULT '',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (asset_scope_id, cpe_product_key, cpe)
);

CREATE INDEX IF NOT EXISTS asset_cpe_keys_product_idx
    ON asset_cpe_keys (cpe_product_key, asset_scope_id);
