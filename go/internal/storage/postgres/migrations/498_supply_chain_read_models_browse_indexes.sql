-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12259: fleet-browse covering order indexes for the migration 497
-- supply-chain current-state read models so unfiltered cursor-paged reads
-- (GET /api/v0/supply-chain/code-scanning/alerts,
--  GET /api/v0/supply-chain/secret-scanning/alerts,
--  GET /api/v0/ci-cd/runs,
--  GET /api/v0/ci-cd/deployments)
-- execute as pure index scans in keyset order with zero Seq Scan and zero
-- external sort. sbom_components_current already uses its primary key
-- (scope_id, document_id, component_key) for unfiltered browse.

CREATE INDEX IF NOT EXISTS security_scanning_alerts_current_kind_updated_idx
    ON security_scanning_alerts_current (alert_kind, provider_updated_at DESC, alert_key, scope_id, provider, repository_id);

CREATE INDEX IF NOT EXISTS cicd_runs_current_started_browse_idx
    ON cicd_runs_current (started_at DESC, scope_id, provider, run_id, run_attempt);

CREATE INDEX IF NOT EXISTS cicd_deployments_current_created_browse_idx
    ON cicd_deployments_current (provider_created_at DESC, scope_id, provider, deployment_id);
