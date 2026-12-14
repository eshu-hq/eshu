-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12262: indexed current-state read models for Jira work items and the
-- HashiCorp Vault structural inventory. Before this migration work_item.record
-- and work_item.external_link rows lived only in raw fact_records, and the
-- Vault mount, role, policy, KV-metadata, and identity facts had no read
-- model at all.
--
-- Writers are reducer projectors:
--   work_items_current       work_item_read_model
--   vault_inventory_current  secrets_iam_trust_chain (vault inventory hook)
--
-- Both tables follow the #12257 write contract with the #12769
-- generation-aware fence. scope_id references ingestion_scopes ON DELETE
-- CASCADE so scope retirement removes the rows at phase 3. Within one
-- generation an upsert replaces a stored row only with a higher fencing_token,
-- or the same token and an observed_at no older than the stored one. Across
-- generations the later observed_at wins, then the higher token, then the
-- bytewise greater generation_id (COLLATE "C"). A stale retry never regresses
-- newer state and an identical replay converges. A tombstoned fact deletes its
-- row under the same rule.
--
-- Status, state, kind, and type columns are low cardinality, so no index leads
-- with one alone without a more selective or ordering column.

-- One row per Jira issue. The primary key is the collector's own identity
-- for work_item.record (provider, provider_work_item_id); work_item_key (for
-- example PROJ-123) is mutable across a project move, so it is indexed rather
-- than keyed. updated_at, created_at, and resolved_at are provider times;
-- row_updated_at is when Eshu last wrote the row. The Jira collector is
-- incremental (JQL updated-since windows), so a generation carries only the
-- issues that changed: the writer upserts and deletes on tombstones, and
-- never prunes absent rows. external_links and linked_repository_ids are
-- aggregated from the same generation's work_item.external_link facts.
-- Assignee and reporter identity are never stored.
CREATE TABLE IF NOT EXISTS work_items_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    provider_work_item_id TEXT NOT NULL,
    work_item_key TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    project_key TEXT NOT NULL DEFAULT '',
    project_name TEXT NOT NULL DEFAULT '',
    issue_type TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    priority TEXT NOT NULL DEFAULT '',
    resolution TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    source_url TEXT NOT NULL DEFAULT '',
    parent_key TEXT NOT NULL DEFAULT '',
    epic_key TEXT NOT NULL DEFAULT '',
    sprint_name TEXT NOT NULL DEFAULT '',
    sprint_state TEXT NOT NULL DEFAULT '',
    labels TEXT[] NOT NULL DEFAULT '{}'::text[],
    components TEXT[] NOT NULL DEFAULT '{}'::text[],
    fix_versions TEXT[] NOT NULL DEFAULT '{}'::text[],
    subtask_keys TEXT[] NOT NULL DEFAULT '{}'::text[],
    issue_links JSONB NOT NULL DEFAULT '[]'::jsonb,
    linked_repository_ids TEXT[] NOT NULL DEFAULT '{}'::text[],
    external_links JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NULL,
    updated_at TIMESTAMPTZ NULL,
    resolved_at TIMESTAMPTZ NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    row_updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, provider, provider_work_item_id)
);

CREATE INDEX IF NOT EXISTS work_items_current_work_item_key_idx
    ON work_items_current (work_item_key, scope_id);

CREATE INDEX IF NOT EXISTS work_items_current_project_updated_idx
    ON work_items_current (project_key, updated_at DESC, work_item_key)
    WHERE project_key <> '';

CREATE INDEX IF NOT EXISTS work_items_current_project_status_idx
    ON work_items_current (project_key, status, updated_at DESC)
    WHERE project_key <> '';

CREATE INDEX IF NOT EXISTS work_items_current_issue_type_status_idx
    ON work_items_current (issue_type, status, updated_at DESC)
    WHERE issue_type <> '';

CREATE INDEX IF NOT EXISTS work_items_current_priority_status_idx
    ON work_items_current (priority, status, updated_at DESC)
    WHERE priority <> '';

CREATE INDEX IF NOT EXISTS work_items_current_epic_key_idx
    ON work_items_current (epic_key)
    WHERE epic_key <> '';

CREATE INDEX IF NOT EXISTS work_items_current_sprint_idx
    ON work_items_current (sprint_name, sprint_state)
    WHERE sprint_name <> '';

CREATE INDEX IF NOT EXISTS work_items_current_labels_gin_idx
    ON work_items_current USING GIN (labels);

CREATE INDEX IF NOT EXISTS work_items_current_linked_repository_ids_gin_idx
    ON work_items_current USING GIN (linked_repository_ids);

CREATE INDEX IF NOT EXISTS work_items_current_summary_fts_idx
    ON work_items_current USING GIN (
        to_tsvector('english'::regconfig, summary || ' ' || work_item_key)
    );

-- One row per Vault structural object. entity_kind is one of auth_mount,
-- auth_role, acl_policy, secret_engine_mount, kv_metadata, identity_entity,
-- identity_alias, identity_group; entity_key is that kind's collector join
-- key (kv_metadata joins its mount and path fingerprint). SECURITY
-- INVARIANT: this table carries no secret value, token, lease, or credential
-- column. It stores only mount, role, policy, and KV-metadata paths, ACL
-- capabilities, structural counts, and join keys; metadata is a closed,
-- typed set of non-secret structural fields. The Vault collector emits a full
-- snapshot per generation, so a generation with no secrets_iam coverage
-- warning prunes the scope's rows the snapshot no longer lists, under the
-- fencing rule; a partial generation only upserts and deletes on tombstones.
-- updated_at is when Eshu last wrote the row.
CREATE TABLE IF NOT EXISTS vault_inventory_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    entity_kind TEXT NOT NULL,
    entity_key TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    vault_cluster_id TEXT NOT NULL DEFAULT '',
    namespace TEXT NOT NULL DEFAULT '',
    mount_path TEXT NOT NULL DEFAULT '',
    auth_method TEXT NOT NULL DEFAULT '',
    engine_type TEXT NOT NULL DEFAULT '',
    role_name TEXT NOT NULL DEFAULT '',
    policy_name TEXT NOT NULL DEFAULT '',
    kv_path TEXT NOT NULL DEFAULT '',
    group_name TEXT NOT NULL DEFAULT '',
    entity_name TEXT NOT NULL DEFAULT '',
    alias_name TEXT NOT NULL DEFAULT '',
    capabilities TEXT[] NOT NULL DEFAULT '{}'::text[],
    policy_names TEXT[] NOT NULL DEFAULT '{}'::text[],
    bound_service_account_join_keys TEXT[] NOT NULL DEFAULT '{}'::text[],
    bound_service_accounts TEXT[] NOT NULL DEFAULT '{}'::text[],
    bound_namespaces TEXT[] NOT NULL DEFAULT '{}'::text[],
    configured_roles TEXT[] NOT NULL DEFAULT '{}'::text[],
    rules JSONB NOT NULL DEFAULT '[]'::jsonb,
    rule_count INTEGER NOT NULL DEFAULT 0,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, entity_kind, entity_key)
);

CREATE INDEX IF NOT EXISTS vault_inventory_current_cluster_namespace_kind_idx
    ON vault_inventory_current (vault_cluster_id, namespace, entity_kind);

CREATE INDEX IF NOT EXISTS vault_inventory_current_mount_path_idx
    ON vault_inventory_current (mount_path, entity_kind)
    WHERE mount_path <> '';

CREATE INDEX IF NOT EXISTS vault_inventory_current_role_name_idx
    ON vault_inventory_current (role_name)
    WHERE role_name <> '';

CREATE INDEX IF NOT EXISTS vault_inventory_current_policy_name_idx
    ON vault_inventory_current (policy_name)
    WHERE policy_name <> '';

CREATE INDEX IF NOT EXISTS vault_inventory_current_kv_path_idx
    ON vault_inventory_current (kv_path)
    WHERE kv_path <> '';

CREATE INDEX IF NOT EXISTS vault_inventory_current_capabilities_gin_idx
    ON vault_inventory_current USING GIN (capabilities);
