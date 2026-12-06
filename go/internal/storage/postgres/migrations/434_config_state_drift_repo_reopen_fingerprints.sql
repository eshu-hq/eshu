-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12217: fingerprint gate for repository snapshot updates that re-open
-- config_state_drift on uniquely owned active state_snapshot:* scopes.
--
-- One row per repository scope (keyed by scope_id with ON DELETE CASCADE from
-- ingestion_scopes): stores the SHA-256 hex digest of the repository's active
-- HCL TerraformBackend and TerraformResource facts (config_fingerprint) and the
-- generation_id that last updated it. When a subsequent repository generation
-- activates with an identical config_fingerprint,
-- ConfigStateDriftRuntimeTrigger.TriggerConfigStateDriftForRepository hits the
-- fingerprint gate and skips re-opening config_state_drift; when the
-- fingerprint changes (or a repository first declares Terraform config facts),
-- it resolves uniquely owned active state_snapshot:* scopes, re-opens /
-- enqueues config_state_drift, and advances this row while the repository's
-- active_generation_id matches generation_id.
CREATE TABLE IF NOT EXISTS config_state_drift_repo_reopen_fingerprints (
    scope_id TEXT PRIMARY KEY
        REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    config_fingerprint TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
