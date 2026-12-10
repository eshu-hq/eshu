-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12237: fleet browse read indexes for GET /api/v0/incidents (list_incidents)
-- over incidents_current (474).
--
-- * fleet_created_browse_idx serves unfiltered fleet browse pages ordered by
--   (created_at DESC NULLS LAST, incident_id, provider, scope_id), so a bounded
--   page walks the index in order and stops at LIMIT without a Seq Scan + Sort.
-- * provider_status_created_idx serves provider + status filtered pages without
--   requiring severity (474's fleet_status_browse_idx places severity before
--   created_at, which prevented index-ordered reads on (provider, status)).
--
-- Lock profile: plain CREATE INDEX takes SHARE on incidents_current for the
-- build. The table was created by 474 in the same unreleased #12238 series, so
-- on every upgrade path the table is empty or holds one fresh projection, and
-- its only writer (the incident read-model reducer) retries a blocked write. A
-- multi-index file cannot use CONCURRENTLY: the coordinator runs only a sole
-- concurrent statement in autocommit mode.
--
-- Write amplification: rows are replaced per scope generation; two btree
-- indexes add bounded maintenance cost and can be dropped without affecting
-- query exactness.
CREATE INDEX IF NOT EXISTS incidents_current_fleet_created_browse_idx
    ON incidents_current (created_at DESC NULLS LAST, incident_id, provider, scope_id);

CREATE INDEX IF NOT EXISTS incidents_current_provider_status_created_idx
    ON incidents_current (provider, status, created_at DESC NULLS LAST, incident_id, scope_id);
