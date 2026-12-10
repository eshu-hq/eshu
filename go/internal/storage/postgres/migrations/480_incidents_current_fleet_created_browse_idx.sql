-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12237: concurrent fleet browse read index for GET /api/v0/incidents
-- (list_incidents) over incidents_current (474).
--
-- Serves unfiltered fleet browse pages and deep seekable cursor continuations
-- ordered by (created_at DESC NULLS LAST, incident_id, provider, scope_id) so
-- bounded pages walk the index in order and stop at LIMIT without a Seq Scan or
-- in-memory Sort.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on incidents_current, never blocking
-- concurrent reducer upserts or API reads on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS incidents_current_fleet_created_browse_idx
    ON incidents_current (created_at DESC NULLS LAST, incident_id, provider, scope_id);
