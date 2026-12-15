-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12857: side table of finding keys extracted from PagerDuty incident
-- alerts (alert_key, summary, title). The incident-side caller replaces one
-- scope generation's rows after its graph phase; the finding-side caller
-- reads candidate incidents back by finding_key after the
-- :CloudSecurityFinding nodes land, so a finding that arrives after its
-- incident still links. finding_key carries exact finding ARNs, exact
-- finding ids, and derived "account_type:<account>:<type>" keys.
--
-- Lock profile: CREATE TABLE on a new empty table takes no lock on existing
-- relations, so live reducer writes are never blocked.
CREATE TABLE IF NOT EXISTS incident_finding_keys (
    finding_key   text NOT NULL,
    incident_uid  text NOT NULL,
    scope_id      text NOT NULL,
    generation_id text NOT NULL,
    title         text NOT NULL DEFAULT '',
    alert_key     text NOT NULL DEFAULT '',
    summary       text NOT NULL DEFAULT '',
    created_at    timestamptz,
    PRIMARY KEY (finding_key, incident_uid)
);

-- The finding-side lookup is an equality probe on finding_key alone; the
-- primary key already serves it. This index serves the incident-side
-- replace, which deletes one scope generation's rows before inserting the
-- fresh set.
CREATE INDEX IF NOT EXISTS incident_finding_keys_scope_generation_idx
    ON incident_finding_keys (scope_id, generation_id);
