-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Register active and retired declarative correlation rule packs so reducer
-- startup can detect digest upgrades (reopening active scopes) and pack
-- removals (retracting owned graph outputs before retirement), and so read-only
-- API consumers can inspect registered pack metadata and granted outputs.

CREATE TABLE IF NOT EXISTS rule_pack_registry (
    name              TEXT        PRIMARY KEY,
    domain            TEXT        NOT NULL,
    source            TEXT        NOT NULL CHECK (source IN ('embedded', 'external')),
    version           TEXT        NOT NULL,
    pack_digest       TEXT        NOT NULL,
    evidence_source   TEXT        NOT NULL,
    worker_lane       TEXT        NOT NULL,
    provenance_prefix TEXT        NOT NULL DEFAULT '',
    granted_outputs   JSONB       NOT NULL DEFAULT '{}'::jsonb,
    pack_metadata     JSONB       NOT NULL DEFAULT '{}'::jsonb,
    status            TEXT        NOT NULL CHECK (status IN ('active', 'retired')),
    registered_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    retired_at        TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS rule_pack_registry_active_domain_uidx
    ON rule_pack_registry (domain)
    WHERE status = 'active';

CREATE INDEX IF NOT EXISTS rule_pack_registry_status_domain_idx
    ON rule_pack_registry (status, domain);
