-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12237: concurrent (provider, status) browse read index for GET
-- /api/v0/incidents (list_incidents) over incidents_current (474).
--
-- Serves provider + status filtered pages without requiring severity (474's
-- fleet_status_browse_idx places severity before created_at, which prevented
-- index-ordered reads on (provider, status)).
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on incidents_current, never blocking
-- concurrent reducer upserts or API reads on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS incidents_current_provider_status_created_idx
    ON incidents_current (provider, status, created_at DESC NULLS LAST, incident_id, scope_id);
