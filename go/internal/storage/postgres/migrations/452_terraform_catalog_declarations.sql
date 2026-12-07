-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12225: generation-scoped Terraform provider and module declaration catalog
-- tables. Both cascade from ingestion_scopes(scope_id) on scope retirement
-- and carry generation-leading indexes so PruneSupersededGenerations explicitly
-- deletes superseded-generation rows via index scan without a scope_generations FK.
CREATE TABLE IF NOT EXISTS terraform_provider_declarations (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    -- PruneSupersededGenerations explicitly deletes superseded-generation rows using terraform_provider_declarations_generation_idx.
    generation_id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    relative_path TEXT NOT NULL,
    line_number INTEGER NOT NULL CHECK (line_number >= 0),
    provider_name TEXT NOT NULL,
    provider_source TEXT NOT NULL,
    source_kind TEXT NOT NULL CHECK (source_kind IN ('lockfile', 'required_providers', 'provider_block', 'applied_state')),
    raw_version TEXT NOT NULL DEFAULT '',
    constraints TEXT NOT NULL DEFAULT '',
    spec_kind TEXT NOT NULL CHECK (spec_kind IN ('exact', 'partial', 'range', 'unresolved')),
    version_major INTEGER CHECK (version_major IS NULL OR version_major >= 0),
    version_minor INTEGER CHECK (version_minor IS NULL OR version_minor >= 0),
    version_patch INTEGER CHECK (version_patch IS NULL OR version_patch >= 0),
    hash_count INTEGER NOT NULL DEFAULT 0 CHECK (hash_count >= 0),
    provider_alias TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, relative_path, line_number, source_kind, provider_name, provider_alias)
);

CREATE INDEX IF NOT EXISTS terraform_provider_declarations_source_ver_idx
    ON terraform_provider_declarations (provider_source, version_major, version_minor, version_patch);

CREATE INDEX IF NOT EXISTS terraform_provider_declarations_repo_kind_idx
    ON terraform_provider_declarations (repo_id, source_kind);

CREATE INDEX IF NOT EXISTS terraform_provider_declarations_generation_idx
    ON terraform_provider_declarations (generation_id);

CREATE TABLE IF NOT EXISTS terraform_module_declarations (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    -- PruneSupersededGenerations explicitly deletes superseded-generation rows using terraform_module_declarations_generation_idx.
    generation_id TEXT NOT NULL,
    repo_id TEXT NOT NULL,
    relative_path TEXT NOT NULL,
    line_number INTEGER NOT NULL CHECK (line_number >= 0),
    module_name TEXT NOT NULL,
    source TEXT NOT NULL,
    normalized_source TEXT NOT NULL,
    source_kind TEXT NOT NULL CHECK (source_kind IN ('registry', 'git', 'local')),
    raw_version TEXT NOT NULL DEFAULT '',
    spec_kind TEXT NOT NULL CHECK (spec_kind IN ('exact', 'partial', 'range', 'unresolved')),
    version_major INTEGER CHECK (version_major IS NULL OR version_major >= 0),
    version_minor INTEGER CHECK (version_minor IS NULL OR version_minor >= 0),
    version_patch INTEGER CHECK (version_patch IS NULL OR version_patch >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, relative_path, line_number, module_name)
);

CREATE INDEX IF NOT EXISTS terraform_module_declarations_source_ver_idx
    ON terraform_module_declarations (normalized_source, version_major, version_minor, version_patch);

CREATE INDEX IF NOT EXISTS terraform_module_declarations_repo_kind_idx
    ON terraform_module_declarations (repo_id, source_kind);

CREATE INDEX IF NOT EXISTS terraform_module_declarations_generation_idx
    ON terraform_module_declarations (generation_id);
