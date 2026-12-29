-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Reducer-derived owning repository for live Kubernetes workloads and
-- GitOps applications (#13488). Written by the
-- kubernetes_topology_materialization domain from graph-reproducible
-- DEPLOYS_FROM / SYNCS_RESOURCE / BINDS_LIVE_WORKLOAD evidence; joined to
-- kubernetes_live_objects_current at read time by (cluster_id, object_id).
-- The collector-written 466 owning_repo_id column stays untouched for the
-- expand-contract window.
--
-- Pure DDL only: zero DML, zero triggers, zero fact_records locks.
CREATE TABLE IF NOT EXISTS kubernetes_live_object_ownership_current (
    cluster_id TEXT NOT NULL,
    object_id TEXT NOT NULL,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    owning_repo_id TEXT NOT NULL CHECK (owning_repo_id <> ''),
    ownership_source TEXT NOT NULL CHECK (ownership_source IN ('binds_live_workload', 'gitops_deploys_from', 'deploys_from')),
    gitops_application_uid TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (cluster_id, object_id)
);

CREATE INDEX IF NOT EXISTS kubernetes_live_object_ownership_current_owning_repo_idx
    ON kubernetes_live_object_ownership_current (owning_repo_id, cluster_id, object_id);

CREATE INDEX IF NOT EXISTS kubernetes_live_object_ownership_current_scope_idx
    ON kubernetes_live_object_ownership_current (scope_id, cluster_id, object_id);
