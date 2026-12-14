-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12263: containment index on work_items_current.external_links (501) for
-- the Incident -[:TRACKED_BY]-> WorkItem graph bridge.
--
-- When an incident.record generation commits, the reducer reads every
-- work_items_current row whose external_links holds a link with one of the
-- generation's incident URL fingerprints:
--   external_links @> jsonb_build_array(jsonb_build_object('url_fingerprint', $fp))
-- once per fingerprint (workitem/readmodel listCurrentByLinkFingerprintsSQL).
-- A fingerprint is a sha256 of one sanitized URL, so each probe matches a
-- handful of rows; without this index every incident generation would scan
-- the whole table. jsonb_path_ops indexes only the containment operator,
-- which is the only operator any reader applies to this column, and is
-- smaller than the default jsonb_ops.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on work_items_current, never blocking
-- concurrent reducer upserts or reads on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS work_items_current_external_links_gin
    ON work_items_current USING gin (external_links jsonb_path_ops);
