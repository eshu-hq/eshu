-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
-- NO_TRANSACTION

-- #12268: partial index backing latest_vulnerability_planner_runs in
-- supply-chain readiness queries without a sequential scan over workflow_runs.
CREATE INDEX CONCURRENTLY IF NOT EXISTS workflow_runs_vuln_intel_latest_idx
    ON workflow_runs (
        (COALESCE(NULLIF(TRIM(requested_scope_set->>'collector_instance_id'), ''), requested_collector)),
        updated_at DESC
    )
    WHERE requested_collector = 'vulnerability_intelligence';
