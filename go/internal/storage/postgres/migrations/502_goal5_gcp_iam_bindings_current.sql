-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12262: current-state read model of GCP IAM policy bindings. Before this
-- migration gcp_iam_policy_observation facts lived only in raw fact_records
-- and no reducer consumed them.
--
-- Writer: the gcp_iam_binding_read_model reducer domain.
--
-- One row per gcp_iam_policy_observation fact: one role on one Cloud Asset
-- Inventory resource, optionally under one IAM condition. binding_key hashes
-- the collector's stable-key inputs (full_resource_name, asset_type, role,
-- condition_fingerprint), so a resource with many roles has one row per role
-- and the same role with and without a condition is two rows. Two scopes that
-- observe the same binding keep one row each; readers dedupe by binding_key.
--
-- The table follows the #12257 write contract with the #12769
-- generation-aware fence. scope_id references ingestion_scopes ON DELETE
-- CASCADE so scope retirement removes the rows at phase 3. Within one
-- generation an upsert replaces a stored row only with a higher fencing_token,
-- or the same token and an observed_at no older than the stored one. Across
-- generations the later observed_at wins, then the higher token, then the
-- bytewise greater generation_id (COLLATE "C"). A tombstoned fact deletes its
-- row under the same rule. A complete generation (no gcp_collection_warning,
-- no quarantined fact) prunes the scope's rows it no longer lists, only when
-- its fence strictly outranks them.
--
-- PRIVACY INVARIANT: members holds only the collector's member_class and
-- member_fingerprint pairs. member_principals holds only non-personal
-- plaintext principals (service accounts, principal sets, special groups);
-- the writer rejects "user:" and "group:" members. The table has no
-- cloud_resource_uid (IAM observations carry no location) and no member count
-- (the collector truncates large member lists).
--
-- No secondary index: the primary key serves the writer's scope scan, prune
-- anti-join, and point upsert. Read indexes land with the read surface.
CREATE TABLE IF NOT EXISTS gcp_iam_bindings_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    binding_key TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    full_resource_name TEXT NOT NULL,
    asset_type TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL,
    condition_present BOOLEAN NULL,
    condition_fingerprint TEXT NOT NULL DEFAULT '',
    etag_fingerprint TEXT NOT NULL DEFAULT '',
    members JSONB NOT NULL DEFAULT '[]'::jsonb,
    member_principals TEXT[] NOT NULL DEFAULT '{}'::text[],
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, binding_key)
);
