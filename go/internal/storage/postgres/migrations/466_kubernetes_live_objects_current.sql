-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12230: bounded current-state read model for live Kubernetes objects
-- (kubernetes_live.* object facts) written by the
-- kubernetes_namespace_materialization reducer domain and served by the
-- #12232 fleet Kubernetes object search, summary, and topology surfaces.
--
-- Rows are keyed by (cluster_id, object_id): object_id is the collector's
-- replay-stable identity for one live object, so the table holds exactly one
-- current row per live object. fencing_token and observed_at order writes:
-- an upsert only replaces a row when it carries a higher fencing_token, or
-- the same token and an observed_at no older than the stored one, so a stale
-- retry never regresses newer state. scope_id references ingestion_scopes ON
-- DELETE CASCADE so scope retirement removes the rows at phase 3.
--
-- Security invariant: no column holds Secret or ConfigMap data values.
-- metadata_summary carries an explicit per-kind allowlist of metadata fields
-- (ports, storage class, data key names, reference names, sync revisions);
-- object annotations are never stored.
CREATE TABLE IF NOT EXISTS kubernetes_live_objects_current (
    cluster_id TEXT NOT NULL,
    object_id TEXT NOT NULL,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    namespace TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT '',
    api_version TEXT NOT NULL DEFAULT '',
    group_version_resource TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    uid TEXT NOT NULL DEFAULT '',
    service_account TEXT NOT NULL DEFAULT '',
    node_name TEXT NOT NULL DEFAULT '',
    pod_phase TEXT NOT NULL DEFAULT '',
    desired_replicas INTEGER NULL,
    ready_replicas INTEGER NULL,
    available_replicas INTEGER NULL,
    labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    image_refs TEXT[] NOT NULL DEFAULT '{}'::text[],
    hostnames TEXT[] NOT NULL DEFAULT '{}'::text[],
    lb_hostnames TEXT[] NOT NULL DEFAULT '{}'::text[],
    argocd_app TEXT NOT NULL DEFAULT '',
    owning_repo_id TEXT NOT NULL DEFAULT '',
    workload_id TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    node_instance_type TEXT NOT NULL DEFAULT '',
    observation_source TEXT NOT NULL DEFAULT '',
    metadata_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (cluster_id, object_id)
);

-- Keyset browse and the cluster/namespace/kind filters.
CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_browse_idx
    ON kubernetes_live_objects_current (cluster_id, namespace, kind, name, object_id);

-- Scope-bounded reads and the complete-generation stale-object prune.
CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_scope_idx
    ON kubernetes_live_objects_current (scope_id, cluster_id, object_id);

-- Cross-cluster kind/name search.
CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_kind_name_idx
    ON kubernetes_live_objects_current (kind, name, object_id);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_service_account_idx
    ON kubernetes_live_objects_current (service_account)
    WHERE service_account <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_node_name_idx
    ON kubernetes_live_objects_current (node_name)
    WHERE node_name <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_owning_repo_idx
    ON kubernetes_live_objects_current (owning_repo_id)
    WHERE owning_repo_id <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_workload_idx
    ON kubernetes_live_objects_current (workload_id)
    WHERE workload_id <> '';

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_argocd_app_idx
    ON kubernetes_live_objects_current (argocd_app)
    WHERE argocd_app <> '';

-- jsonb_path_ops serves the label containment filter (labels @> '{"k":"v"}').
CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_labels_gin_idx
    ON kubernetes_live_objects_current USING GIN (labels jsonb_path_ops);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_image_refs_gin_idx
    ON kubernetes_live_objects_current USING GIN (image_refs);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_hostnames_gin_idx
    ON kubernetes_live_objects_current USING GIN (hostnames);

CREATE INDEX IF NOT EXISTS kubernetes_live_objects_current_lb_hostnames_gin_idx
    ON kubernetes_live_objects_current USING GIN (lb_hostnames);
