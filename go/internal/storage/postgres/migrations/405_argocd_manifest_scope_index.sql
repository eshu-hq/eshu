-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11942: per-(scope_id, generation_id) index of ArgoCD manifest bearing and
-- generator config presence so deferred backfill memo probes and ArgoCD
-- generator config loads avoid scanning fact_records across non-bearing
-- partitions.
CREATE TABLE IF NOT EXISTS argocd_manifest_scope_index (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    has_argocd_manifest BOOLEAN NOT NULL DEFAULT FALSE,
    has_generator_config BOOLEAN NOT NULL DEFAULT FALSE,
    generator_config_paths TEXT[] NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id)
);

CREATE INDEX IF NOT EXISTS argocd_manifest_scope_index_bearing_idx
    ON argocd_manifest_scope_index (scope_id, generation_id)
    WHERE has_argocd_manifest;

CREATE INDEX IF NOT EXISTS argocd_manifest_scope_index_gen_config_idx
    ON argocd_manifest_scope_index (scope_id, generation_id)
    WHERE has_generator_config;
