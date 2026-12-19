-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12785: latest collection-coverage state per (scope, alert_kind, provider)
-- for security_scanning_alerts_current, written by the same reducer
-- projector under the same per-scope advisory lock, active-generation gate,
-- and generation-aware fencing guard (#12769) as the alert rows themselves.
--
-- One row records whether the scope generation that last projected alerts
-- was a proven-complete collection ("complete") or a bounded one
-- ("incomplete": page-capped, truncated, or otherwise partial). Query
-- handlers read it to surface a bounded-coverage omission instead of
-- presenting a page-capped generation as the full alert set, and the
-- store sweeps superseded alert rows only for a generation this table
-- would record as complete under an explicit whole-generation,
-- zero-quarantine signal. Unstamped legacy generations write no row here,
-- so their absence never proves completeness.
--
-- Metadata only, like security_scanning_alerts_current: incomplete_reasons
-- carries collector-generated labels (for example "page_cap"), never
-- provider free text, a raw secret, or a snippet.
CREATE TABLE IF NOT EXISTS security_scanning_alert_coverage_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    alert_kind TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT '',
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    coverage_state TEXT NOT NULL,
    truncated BOOLEAN NOT NULL DEFAULT FALSE,
    pages_fetched BIGINT NULL,
    state_filter TEXT NOT NULL DEFAULT '',
    incomplete_reasons TEXT[] NOT NULL DEFAULT '{}'::text[],
    source_freshness TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, alert_kind, provider),
    CONSTRAINT security_scanning_alert_coverage_state_check
        CHECK (coverage_state IN ('complete', 'incomplete')),
    CONSTRAINT security_scanning_alert_coverage_kind_check
        CHECK (alert_kind IN ('code_scanning', 'secret_scanning'))
);

-- Query handlers ask "is any scope in this grant's latest generation
-- incomplete for this alert kind?", keyed by scope and kind; coverage_state
-- alone is low cardinality, so it never leads an index.
CREATE INDEX IF NOT EXISTS security_scanning_alert_coverage_current_scope_kind_idx
    ON security_scanning_alert_coverage_current (scope_id, alert_kind, coverage_state);
