-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 2B-1: normalized vulnerability catalog lookup indexes and
-- resumable backfill state table. Both catalog index tables cascade at
-- generation retention 2d (REFERENCES scope_generations(generation_id) ON DELETE
-- CASCADE) and carry dedicated generation_id indexes for fast cascade deletes.
CREATE TABLE IF NOT EXISTS vuln_catalog_package_index (
    scope_id      TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    fact_id       TEXT NOT NULL,
    cve_id        TEXT NOT NULL DEFAULT '',
    advisory_id   TEXT NOT NULL DEFAULT '',
    key_kind      TEXT NOT NULL,
    ecosystem     TEXT NOT NULL DEFAULT '',
    lookup_key    TEXT NOT NULL,
    source        TEXT NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, fact_id, key_kind, ecosystem, lookup_key)
);

CREATE INDEX IF NOT EXISTS vuln_catalog_package_index_lookup_idx
    ON vuln_catalog_package_index (key_kind, ecosystem, lookup_key, scope_id, generation_id);

CREATE INDEX IF NOT EXISTS vuln_catalog_package_index_scope_gen_idx
    ON vuln_catalog_package_index (scope_id, generation_id);

CREATE INDEX IF NOT EXISTS vuln_catalog_package_index_gen_fk_idx
    ON vuln_catalog_package_index (generation_id);

CREATE INDEX IF NOT EXISTS vuln_catalog_package_index_cve_idx
    ON vuln_catalog_package_index (cve_id, scope_id, generation_id)
    WHERE cve_id <> '';

CREATE TABLE IF NOT EXISTS vuln_catalog_cpe_index (
    scope_id           TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id      TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    fact_id            TEXT NOT NULL,
    cve_id             TEXT NOT NULL DEFAULT '',
    advisory_id        TEXT NOT NULL DEFAULT '',
    cpe_product_key    TEXT NOT NULL,
    criteria           TEXT NOT NULL,
    unbounded_wildcard BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, fact_id, cpe_product_key)
);

CREATE INDEX IF NOT EXISTS vuln_catalog_cpe_index_product_idx
    ON vuln_catalog_cpe_index (cpe_product_key, scope_id, generation_id)
    WHERE NOT unbounded_wildcard;

CREATE INDEX IF NOT EXISTS vuln_catalog_cpe_index_scope_gen_idx
    ON vuln_catalog_cpe_index (scope_id, generation_id);

CREATE INDEX IF NOT EXISTS vuln_catalog_cpe_index_gen_fk_idx
    ON vuln_catalog_cpe_index (generation_id);

CREATE INDEX IF NOT EXISTS vuln_catalog_cpe_index_cve_idx
    ON vuln_catalog_cpe_index (cve_id, scope_id, generation_id)
    WHERE cve_id <> '';

CREATE TABLE IF NOT EXISTS supply_chain_impact_catalog_asset_index_state (
    marker_name          TEXT PRIMARY KEY,
    cursor_scope_id      TEXT NOT NULL DEFAULT '',
    cursor_generation_id TEXT NOT NULL DEFAULT '',
    scopes_processed     BIGINT NOT NULL DEFAULT 0,
    rows_written         BIGINT NOT NULL DEFAULT 0,
    completed_at         TIMESTAMPTZ,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
