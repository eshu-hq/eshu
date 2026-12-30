-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Reducer-maintained current-state read model for provider security-alert
-- reconciliations (eshu-hq/eshu-api#937). Populated by
-- PostgresSecurityAlertReconciliationWriter alongside
-- reducer_security_alert_reconciliation facts so /count and /inventory avoid
-- per-scope LATERAL probes and TOASTed JSONB payload extraction at fleet scale.
--
-- Pure DDL only: zero DML, zero triggers, zero fact_records locks.
CREATE TABLE IF NOT EXISTS security_alert_reconciliations_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    fact_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    provider_alert_id TEXT NOT NULL DEFAULT '',
    provider_alert_number TEXT NOT NULL DEFAULT '',
    provider_repository_id TEXT NOT NULL DEFAULT '',
    payload_scope_id TEXT NOT NULL DEFAULT '',
    repository_id TEXT NOT NULL DEFAULT '',
    package_id TEXT NOT NULL DEFAULT '',
    provider_state TEXT NOT NULL DEFAULT '',
    reconciliation_status TEXT NOT NULL DEFAULT '',
    source_freshness TEXT NOT NULL DEFAULT '',
    collection_coverage_state TEXT NOT NULL DEFAULT '',
    cve_ids TEXT[] NOT NULL DEFAULT '{}',
    ghsa_ids TEXT[] NOT NULL DEFAULT '{}',
    observed_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, fact_id)
);

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_repository_idx
    ON security_alert_reconciliations_current (repository_id)
    WHERE (repository_id <> '');

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_provider_repo_idx
    ON security_alert_reconciliations_current (provider_repository_id)
    WHERE (provider_repository_id <> '');

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_package_idx
    ON security_alert_reconciliations_current (package_id)
    WHERE (package_id <> '');

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_provider_status_idx
    ON security_alert_reconciliations_current (provider, reconciliation_status);

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_cve_ids_gin_idx
    ON security_alert_reconciliations_current USING gin (cve_ids);

CREATE INDEX IF NOT EXISTS security_alert_reconciliations_current_ghsa_ids_gin_idx
    ON security_alert_reconciliations_current USING gin (ghsa_ids);
