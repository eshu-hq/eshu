-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12257: indexed current-state read models for the expanded supply-chain
-- sources. Before this migration sbom.component rows lived only in raw
-- fact_records (a 100-item preview on attachment rows), code and secret
-- scanning alerts had no read model, and CI/CD runs and deployments were
-- reachable only through correlation joins.
--
-- Writers are reducer-domain projectors:
--   sbom_components_current           sbom_attestation_attachment
--   security_scanning_alerts_current  security_alert_reconciliation
--   cicd_runs_current                 ci_cd_run_correlation
--   cicd_deployments_current          ci_cd_run_correlation
--
-- Every table follows one write contract. scope_id references
-- ingestion_scopes ON DELETE CASCADE so scope retirement removes the rows at
-- phase 3. fencing_token and observed_at order writes: an upsert replaces a
-- stored row only with a strictly higher fencing_token, or the same token and
-- an observed_at no older than the stored one, so a stale retry never
-- regresses newer state and an identical replay converges. A tombstoned fact
-- deletes its row under the same rule.
--
-- Status and state columns are low cardinality, so no index leads with one
-- alone without an ordering column; they are served by composite indexes.

-- One row per SBOM component per document. component_key is the document's
-- own component identity (component_id, bom_ref, spdx_id, then the fact's
-- stable key). A generation that carries a document replaces that document's
-- component set: components the document no longer lists are pruned under
-- the fencing rule. subject_digest, repository_ids, and workload_ids come
-- from the document's attachment decision, so they are only as precise as
-- that decision (empty when the subject did not resolve).
CREATE TABLE IF NOT EXISTS sbom_components_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    document_id TEXT NOT NULL,
    component_key TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    component_id TEXT NOT NULL DEFAULT '',
    purl TEXT NOT NULL DEFAULT '',
    package_name TEXT NOT NULL DEFAULT '',
    ecosystem TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    licenses TEXT[] NOT NULL DEFAULT '{}'::text[],
    package_id TEXT NOT NULL DEFAULT '',
    cpe TEXT NOT NULL DEFAULT '',
    component_type TEXT NOT NULL DEFAULT '',
    dependency_scope TEXT NOT NULL DEFAULT '',
    supplier_name TEXT NOT NULL DEFAULT '',
    subject_digest TEXT NOT NULL DEFAULT '',
    repository_ids TEXT[] NOT NULL DEFAULT '{}'::text[],
    workload_ids TEXT[] NOT NULL DEFAULT '{}'::text[],
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, document_id, component_key)
);

CREATE INDEX IF NOT EXISTS sbom_components_current_purl_idx
    ON sbom_components_current (purl)
    WHERE purl <> '';

CREATE INDEX IF NOT EXISTS sbom_components_current_package_version_idx
    ON sbom_components_current (package_name, version)
    WHERE package_name <> '';

CREATE INDEX IF NOT EXISTS sbom_components_current_ecosystem_package_idx
    ON sbom_components_current (ecosystem, package_name, version)
    WHERE ecosystem <> '';

CREATE INDEX IF NOT EXISTS sbom_components_current_version_idx
    ON sbom_components_current (version)
    WHERE version <> '';

CREATE INDEX IF NOT EXISTS sbom_components_current_subject_digest_idx
    ON sbom_components_current (subject_digest)
    WHERE subject_digest <> '';

CREATE INDEX IF NOT EXISTS sbom_components_current_licenses_gin_idx
    ON sbom_components_current USING GIN (licenses);

CREATE INDEX IF NOT EXISTS sbom_components_current_repository_ids_gin_idx
    ON sbom_components_current USING GIN (repository_ids);

CREATE INDEX IF NOT EXISTS sbom_components_current_workload_ids_gin_idx
    ON sbom_components_current USING GIN (workload_ids);

-- One row per provider scanning alert. alert_kind is 'code_scanning' or
-- 'secret_scanning'; alert_key is the provider alert id (or number) and
-- falls back to the fact's stable key.
--
-- Security invariant: this table is metadata only. No column holds a raw
-- secret value, a matched snippet, a SARIF message, or a free-text dismissal
-- or resolution comment. secret_type names the detector pattern, never the
-- secret.
CREATE TABLE IF NOT EXISTS security_scanning_alerts_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    alert_kind TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT '',
    repository_id TEXT NOT NULL,
    alert_key TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    provider_repository_id TEXT NOT NULL DEFAULT '',
    repository_name TEXT NOT NULL DEFAULT '',
    provider_alert_id TEXT NOT NULL DEFAULT '',
    provider_alert_number BIGINT NULL,
    state TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL DEFAULT '',
    rule_id TEXT NOT NULL DEFAULT '',
    rule_name TEXT NOT NULL DEFAULT '',
    rule_severity TEXT NOT NULL DEFAULT '',
    cwes TEXT[] NOT NULL DEFAULT '{}'::text[],
    tool_name TEXT NOT NULL DEFAULT '',
    tool_version TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    dismissed_reason TEXT NOT NULL DEFAULT '',
    secret_type TEXT NOT NULL DEFAULT '',
    secret_type_display_name TEXT NOT NULL DEFAULT '',
    validity TEXT NOT NULL DEFAULT '',
    resolution TEXT NOT NULL DEFAULT '',
    push_protection_bypassed BOOLEAN NULL,
    publicly_leaked BOOLEAN NULL,
    multi_repo BOOLEAN NULL,
    location_type TEXT NOT NULL DEFAULT '',
    file_path TEXT NOT NULL DEFAULT '',
    start_line BIGINT NULL,
    end_line BIGINT NULL,
    commit_sha TEXT NOT NULL DEFAULT '',
    ref TEXT NOT NULL DEFAULT '',
    source_url TEXT NOT NULL DEFAULT '',
    provider_created_at TIMESTAMPTZ NULL,
    provider_updated_at TIMESTAMPTZ NULL,
    closed_at TIMESTAMPTZ NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, alert_kind, provider, repository_id, alert_key)
);

CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_repository_idx
    ON security_scanning_alerts_current (repository_id, alert_kind, state);

CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_kind_state_idx
    ON security_scanning_alerts_current (alert_kind, state, severity);

-- Severity lists filter one alert kind by severity and page newest first,
-- so severity is paired with alert_kind and the ordering columns rather than
-- indexed alone.
CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_kind_severity_idx
    ON security_scanning_alerts_current (alert_kind, severity, provider_updated_at DESC, alert_key)
    WHERE severity <> '';

CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_rule_idx
    ON security_scanning_alerts_current (rule_id)
    WHERE rule_id <> '';

CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_secret_type_idx
    ON security_scanning_alerts_current (secret_type)
    WHERE secret_type <> '';

-- One row per provider run attempt. environment comes from the run's
-- ci.environment_observation evidence (the lexically first declared
-- environment), never from shell text.
CREATE TABLE IF NOT EXISTS cicd_runs_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    run_id TEXT NOT NULL,
    run_attempt TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    run_number TEXT NOT NULL DEFAULT '',
    repository_id TEXT NOT NULL DEFAULT '',
    provider_repository_id TEXT NOT NULL DEFAULT '',
    workflow_name TEXT NOT NULL DEFAULT '',
    workflow_id TEXT NOT NULL DEFAULT '',
    workflow_path TEXT NOT NULL DEFAULT '',
    event TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    result TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    commit_sha TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    actor TEXT NOT NULL DEFAULT '',
    triggering_actor TEXT NOT NULL DEFAULT '',
    url TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NULL,
    provider_updated_at TIMESTAMPTZ NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, provider, run_id, run_attempt)
);

CREATE INDEX IF NOT EXISTS cicd_runs_current_repository_idx
    ON cicd_runs_current (repository_id, started_at DESC)
    WHERE repository_id <> '';

CREATE INDEX IF NOT EXISTS cicd_runs_current_workflow_idx
    ON cicd_runs_current (workflow_name, repository_id)
    WHERE workflow_name <> '';

CREATE INDEX IF NOT EXISTS cicd_runs_current_commit_idx
    ON cicd_runs_current (commit_sha)
    WHERE commit_sha <> '';

CREATE INDEX IF NOT EXISTS cicd_runs_current_branch_idx
    ON cicd_runs_current (branch, repository_id)
    WHERE branch <> '';

CREATE INDEX IF NOT EXISTS cicd_runs_current_environment_idx
    ON cicd_runs_current (environment)
    WHERE environment <> '';

CREATE INDEX IF NOT EXISTS cicd_runs_current_status_idx
    ON cicd_runs_current (status, started_at DESC);

-- One row per provider deployment. status is the latest deployment state the
-- provider reported; branch is the deployment ref.
CREATE TABLE IF NOT EXISTS cicd_deployments_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    deployment_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    fact_id TEXT NOT NULL DEFAULT '',
    repository_id TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    original_environment TEXT NOT NULL DEFAULT '',
    commit_sha TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    status_id TEXT NOT NULL DEFAULT '',
    production_environment BOOLEAN NULL,
    transient_environment BOOLEAN NULL,
    environment_url TEXT NOT NULL DEFAULT '',
    log_url TEXT NOT NULL DEFAULT '',
    provider_created_at TIMESTAMPTZ NULL,
    provider_updated_at TIMESTAMPTZ NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, provider, deployment_id)
);

CREATE INDEX IF NOT EXISTS cicd_deployments_current_repository_idx
    ON cicd_deployments_current (repository_id, environment, provider_created_at DESC)
    WHERE repository_id <> '';

CREATE INDEX IF NOT EXISTS cicd_deployments_current_commit_idx
    ON cicd_deployments_current (commit_sha)
    WHERE commit_sha <> '';

CREATE INDEX IF NOT EXISTS cicd_deployments_current_branch_idx
    ON cicd_deployments_current (branch)
    WHERE branch <> '';

CREATE INDEX IF NOT EXISTS cicd_deployments_current_environment_idx
    ON cicd_deployments_current (environment, status);

CREATE INDEX IF NOT EXISTS cicd_deployments_current_status_idx
    ON cicd_deployments_current (status, provider_created_at DESC);
