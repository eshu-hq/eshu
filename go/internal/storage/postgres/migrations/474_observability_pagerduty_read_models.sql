-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12235: indexed current-state read models for observability assets
-- (observability.* facts), PagerDuty entities (incident_routing.* facts), and
-- incidents with triggering alert summaries (incident.record + incident.alert).
--
-- All three tables reference ingestion_scopes(scope_id) ON DELETE CASCADE so
-- scope retirement removes their rows at phase 3, and every row carries
-- (fencing_token, observed_at) for monotonic upsert and complete-generation
-- stale-row pruning.
--
-- Security invariant: no column holds raw log bodies, trace payloads,
-- datasource credentials, PagerDuty integration_key/routing_key, webhook
-- secrets, or user phone/SMS/private emails.

CREATE TABLE IF NOT EXISTS observability_assets_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    asset_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    asset_kind TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT '',
    source_class TEXT NOT NULL DEFAULT '',
    source_instance_id TEXT NOT NULL DEFAULT '',
    provider_object_uid TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL DEFAULT '',
    folder_title TEXT NOT NULL DEFAULT '',
    service_name TEXT NOT NULL DEFAULT '',
    namespace TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    cluster_name TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL DEFAULT '',
    sanitized_url TEXT NOT NULL DEFAULT '',
    tags TEXT[] NOT NULL DEFAULT '{}'::text[],
    datasource_uids TEXT[] NOT NULL DEFAULT '{}'::text[],
    referenced_metrics TEXT[] NOT NULL DEFAULT '{}'::text[],
    labels JSONB NOT NULL DEFAULT '{}'::jsonb,
    metadata_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, asset_id)
);

CREATE INDEX IF NOT EXISTS observability_assets_current_scope_kind_browse_idx
    ON observability_assets_current (scope_id, asset_kind, title, asset_id);

CREATE INDEX IF NOT EXISTS observability_assets_current_fleet_browse_idx
    ON observability_assets_current (asset_kind, provider, source_instance_id, title, asset_id);

CREATE INDEX IF NOT EXISTS observability_assets_current_provider_instance_idx
    ON observability_assets_current (provider, source_instance_id, asset_kind, asset_id);

CREATE INDEX IF NOT EXISTS observability_assets_current_service_name_idx
    ON observability_assets_current (service_name, asset_kind, asset_id)
    WHERE service_name <> '';

CREATE INDEX IF NOT EXISTS observability_assets_current_namespace_idx
    ON observability_assets_current (namespace, asset_kind, asset_id)
    WHERE namespace <> '';

CREATE INDEX IF NOT EXISTS observability_assets_current_state_severity_idx
    ON observability_assets_current (asset_kind, state, severity, asset_id)
    WHERE state <> '' OR severity <> '';

CREATE INDEX IF NOT EXISTS observability_assets_current_title_trgm_idx
    ON observability_assets_current USING gin (title gin_trgm_ops);

CREATE INDEX IF NOT EXISTS observability_assets_current_name_trgm_idx
    ON observability_assets_current USING gin (name gin_trgm_ops);

CREATE INDEX IF NOT EXISTS observability_assets_current_labels_gin_idx
    ON observability_assets_current USING gin (labels jsonb_path_ops);

CREATE INDEX IF NOT EXISTS observability_assets_current_tags_gin_idx
    ON observability_assets_current USING gin (tags);

CREATE INDEX IF NOT EXISTS observability_assets_current_metrics_gin_idx
    ON observability_assets_current USING gin (referenced_metrics);

CREATE TABLE IF NOT EXISTS pagerduty_entities_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    entity_kind TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    provider TEXT NOT NULL DEFAULT 'pagerduty',
    name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    service_id TEXT NOT NULL DEFAULT '',
    service_name TEXT NOT NULL DEFAULT '',
    escalation_policy_id TEXT NOT NULL DEFAULT '',
    escalation_policy_name TEXT NOT NULL DEFAULT '',
    vendor_id TEXT NOT NULL DEFAULT '',
    vendor_name TEXT NOT NULL DEFAULT '',
    service_type TEXT NOT NULL DEFAULT '',
    supporting_service_id TEXT NOT NULL DEFAULT '',
    team_ids TEXT[] NOT NULL DEFAULT '{}'::text[],
    team_names TEXT[] NOT NULL DEFAULT '{}'::text[],
    sanitized_html_url TEXT NOT NULL DEFAULT '',
    metadata_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, entity_kind, entity_id)
);

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_scope_kind_browse_idx
    ON pagerduty_entities_current (scope_id, entity_kind, name, entity_id);

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_fleet_browse_idx
    ON pagerduty_entities_current (entity_kind, name, entity_id, scope_id);

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_entity_lookup_idx
    ON pagerduty_entities_current (entity_id, entity_kind, scope_id);

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_service_idx
    ON pagerduty_entities_current (service_id, entity_kind, entity_id)
    WHERE service_id <> '';

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_escalation_policy_idx
    ON pagerduty_entities_current (escalation_policy_id, entity_kind, entity_id)
    WHERE escalation_policy_id <> '';

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_team_ids_gin_idx
    ON pagerduty_entities_current USING gin (team_ids);

CREATE INDEX IF NOT EXISTS pagerduty_entities_current_name_trgm_idx
    ON pagerduty_entities_current USING gin (name gin_trgm_ops);

CREATE TABLE IF NOT EXISTS incidents_current (
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    incident_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fencing_token BIGINT NOT NULL DEFAULT 0,
    incident_number TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    severity TEXT NOT NULL DEFAULT '',
    urgency TEXT NOT NULL DEFAULT '',
    service_id TEXT NOT NULL DEFAULT '',
    service_name TEXT NOT NULL DEFAULT '',
    escalation_policy_id TEXT NOT NULL DEFAULT '',
    escalation_policy_name TEXT NOT NULL DEFAULT '',
    team_ids TEXT[] NOT NULL DEFAULT '{}'::text[],
    team_names TEXT[] NOT NULL DEFAULT '{}'::text[],
    alert_count INTEGER NOT NULL DEFAULT 0,
    triggered_by_rule TEXT NOT NULL DEFAULT '',
    sanitized_html_url TEXT NOT NULL DEFAULT '',
    triggering_alerts JSONB NOT NULL DEFAULT '[]'::jsonb,
    metadata_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NULL,
    incident_updated_at TIMESTAMPTZ NULL,
    resolved_at TIMESTAMPTZ NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, provider, incident_id)
);

CREATE INDEX IF NOT EXISTS incidents_current_scope_browse_idx
    ON incidents_current (scope_id, created_at DESC NULLS LAST, incident_id, provider);

CREATE INDEX IF NOT EXISTS incidents_current_fleet_status_browse_idx
    ON incidents_current (provider, status, severity, created_at DESC NULLS LAST, incident_id);

CREATE INDEX IF NOT EXISTS incidents_current_service_id_idx
    ON incidents_current (service_id, status, created_at DESC NULLS LAST, incident_id)
    WHERE service_id <> '';

CREATE INDEX IF NOT EXISTS incidents_current_service_name_idx
    ON incidents_current (service_name, status, created_at DESC NULLS LAST, incident_id)
    WHERE service_name <> '';

CREATE INDEX IF NOT EXISTS incidents_current_updated_at_idx
    ON incidents_current (scope_id, incident_updated_at DESC NULLS LAST, incident_id)
    WHERE incident_updated_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS incidents_current_incident_lookup_idx
    ON incidents_current (incident_id, provider, scope_id);

CREATE INDEX IF NOT EXISTS incidents_current_team_ids_gin_idx
    ON incidents_current USING gin (team_ids);

CREATE INDEX IF NOT EXISTS incidents_current_title_trgm_idx
    ON incidents_current USING gin (title gin_trgm_ops);
