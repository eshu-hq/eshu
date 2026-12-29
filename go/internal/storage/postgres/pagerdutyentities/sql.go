// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// lockScopeSQL serializes writers for one scope_id across both
// pagerduty_entities_current and incidents_current using FIPS-safe 64-bit
// hashtextextended (never md5).
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('pagerduty_entities_current|' || $1, 0))`

// scopeProbeSQL is the #12436 zero-refresh probe. Column one answers
// whether the scope owns any pagerduty_entities_current or incidents_current
// row: both primary keys lead with scope_id, so each arm is one bounded
// index-prefix probe that stops at the first row. Column two reads the
// scope's active generation from the ingestion_scopes primary key so the
// reducer can refuse a superseded generation before it touches the graph.
const scopeProbeSQL = `SELECT EXISTS (SELECT 1 FROM pagerduty_entities_current WHERE scope_id = $1)
    OR EXISTS (SELECT 1 FROM incidents_current WHERE scope_id = $1),
    (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1)`

const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

const generationWatermarkSQL = `
SELECT observed_at
FROM scope_generations
WHERE scope_id = $1
  AND generation_id = $2`

const generationCommitFenceSQL = `
SELECT MAX(fencing_token)
FROM generation_commit_fences
WHERE generation_id = $1
  AND scope_id = $2`

var upsertEntitiesSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[]
    ) AS u(
        scope_id, entity_kind, entity_id, generation_id, fencing_token_raw,
        provider, name, description, service_id, service_name,
        escalation_policy_id, escalation_policy_name, vendor_id, vendor_name, service_type,
        supporting_service_id, team_ids_json, team_names_json, sanitized_html_url, metadata_summary_json,
        observed_at_raw
    )
)
INSERT INTO pagerduty_entities_current (
    scope_id, entity_kind, entity_id, generation_id, fencing_token,
    provider, name, description, service_id, service_name,
    escalation_policy_id, escalation_policy_name, vendor_id, vendor_name, service_type,
    supporting_service_id, team_ids, team_names, sanitized_html_url, metadata_summary,
    observed_at, updated_at
)
SELECT
    i.scope_id, i.entity_kind, i.entity_id, i.generation_id, i.fencing_token_raw::bigint,
    i.provider, i.name, i.description, i.service_id, i.service_name,
    i.escalation_policy_id, i.escalation_policy_name, i.vendor_id, i.vendor_name, i.service_type,
    i.supporting_service_id,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.team_ids_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.team_names_json::jsonb)), '{}'::text[]),
    i.sanitized_html_url, i.metadata_summary_json::jsonb, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, entity_kind, entity_id) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    provider = EXCLUDED.provider,
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    service_id = EXCLUDED.service_id,
    service_name = EXCLUDED.service_name,
    escalation_policy_id = EXCLUDED.escalation_policy_id,
    escalation_policy_name = EXCLUDED.escalation_policy_name,
    vendor_id = EXCLUDED.vendor_id,
    vendor_name = EXCLUDED.vendor_name,
    service_type = EXCLUDED.service_type,
    supporting_service_id = EXCLUDED.supporting_service_id,
    team_ids = EXCLUDED.team_ids,
    team_names = EXCLUDED.team_names,
    sanitized_html_url = EXCLUDED.sanitized_html_url,
    metadata_summary = EXCLUDED.metadata_summary,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("pagerduty_entities_current.generation_id", "pagerduty_entities_current.fencing_token", "pagerduty_entities_current.observed_at",
	"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

var deleteEntityTombstonesSQL = `
DELETE FROM pagerduty_entities_current AS t
USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[]) AS d(entity_kind, entity_id, generation_id, fencing_token_raw, observed_at_raw)
WHERE t.scope_id = $1
  AND t.entity_kind = d.entity_kind
  AND t.entity_id = d.entity_id
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)

var pruneAbsentEntitiesSQL = `
DELETE FROM pagerduty_entities_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(entity_kind, entity_id)
      WHERE k.entity_kind = t.entity_kind
        AND k.entity_id = t.entity_id
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"$4", "$5", "$6", false)

const pruneAbsentEntitiesByWatermarkSQL = `
DELETE FROM pagerduty_entities_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(entity_kind, entity_id)
      WHERE k.entity_kind = t.entity_kind
        AND k.entity_id = t.entity_id
  )
  AND t.observed_at < $4`

var upsertIncidentsSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::text[]
    ) AS u(
        scope_id, provider, incident_id, generation_id, fencing_token_raw,
        incident_number, title, status, severity, urgency,
        service_id, service_name, escalation_policy_id, escalation_policy_name, team_ids_json,
        team_names_json, alert_count_raw, triggered_by_rule, sanitized_html_url, triggering_alerts_json,
        metadata_summary_json, created_at_raw, incident_updated_at_raw, resolved_at_raw, observed_at_raw
    )
)
INSERT INTO incidents_current (
    scope_id, provider, incident_id, generation_id, fencing_token,
    incident_number, title, status, severity, urgency,
    service_id, service_name, escalation_policy_id, escalation_policy_name, team_ids,
    team_names, alert_count, triggered_by_rule, sanitized_html_url, triggering_alerts,
    metadata_summary, created_at, incident_updated_at, resolved_at, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.incident_id, i.generation_id, i.fencing_token_raw::bigint,
    i.incident_number, i.title, i.status, i.severity, i.urgency,
    i.service_id, i.service_name, i.escalation_policy_id, i.escalation_policy_name,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.team_ids_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.team_names_json::jsonb)), '{}'::text[]),
    i.alert_count_raw::integer, i.triggered_by_rule, i.sanitized_html_url, i.triggering_alerts_json::jsonb,
    i.metadata_summary_json::jsonb,
    NULLIF(i.created_at_raw, '')::timestamptz,
    NULLIF(i.incident_updated_at_raw, '')::timestamptz,
    NULLIF(i.resolved_at_raw, '')::timestamptz,
    i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, incident_id) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    incident_number = EXCLUDED.incident_number,
    title = EXCLUDED.title,
    status = EXCLUDED.status,
    severity = EXCLUDED.severity,
    urgency = EXCLUDED.urgency,
    service_id = EXCLUDED.service_id,
    service_name = EXCLUDED.service_name,
    escalation_policy_id = EXCLUDED.escalation_policy_id,
    escalation_policy_name = EXCLUDED.escalation_policy_name,
    team_ids = EXCLUDED.team_ids,
    team_names = EXCLUDED.team_names,
    alert_count = EXCLUDED.alert_count,
    triggered_by_rule = EXCLUDED.triggered_by_rule,
    sanitized_html_url = EXCLUDED.sanitized_html_url,
    triggering_alerts = EXCLUDED.triggering_alerts,
    metadata_summary = EXCLUDED.metadata_summary,
    created_at = EXCLUDED.created_at,
    incident_updated_at = EXCLUDED.incident_updated_at,
    resolved_at = EXCLUDED.resolved_at,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("incidents_current.generation_id", "incidents_current.fencing_token", "incidents_current.observed_at",
	"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

var deleteIncidentTombstonesSQL = `
DELETE FROM incidents_current AS t
USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[]) AS d(provider, incident_id, generation_id, fencing_token_raw, observed_at_raw)
WHERE t.scope_id = $1
  AND t.provider = d.provider
  AND t.incident_id = d.incident_id
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)

var pruneAbsentIncidentsSQL = `
DELETE FROM incidents_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, incident_id)
      WHERE k.provider = t.provider
        AND k.incident_id = t.incident_id
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"$4", "$5", "$6", false)

const pruneAbsentIncidentsByWatermarkSQL = `
DELETE FROM incidents_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, incident_id)
      WHERE k.provider = t.provider
        AND k.incident_id = t.incident_id
  )
  AND t.observed_at < $4`
