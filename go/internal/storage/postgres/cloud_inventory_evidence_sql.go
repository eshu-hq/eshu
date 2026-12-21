// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// listCloudInventorySourceFactsForGenerationQuery returns the provider
// cloud-inventory source facts for one sealed collector generation. It loads the
// three shared inventory source fact kinds (aws_resource, gcp_cloud_resource,
// azure_cloud_resource) and projects the provider-native raw identity strictly
// from the key that fact kind's own provider preserves it under: AWS arn, GCP
// full_resource_name, and Azure arm_resource_id. Selecting per fact kind (not a
// blind COALESCE across every provider key) prevents one provider's stray key
// from supplying a raw identity for a different provider, which would resolve
// into the wrong provider keyspace.
//
// The scope_id + generation_id + fact_kind predicate is served by
// fact_records_scope_generation_idx (scope_id, generation_id, fact_kind,
// observed_at DESC), so the scan is index-bounded to one generation and never
// walks the whole table; a stale generation cannot leak rows into a newer
// admission. is_tombstone = FALSE keeps retired source facts out of canonical
// admission. The raw-identity predicate drops blank-identity rows at the
// database boundary because the reducer cannot key an empty raw identity.
const listCloudInventorySourceFactsForGenerationQuery = `
SELECT
    fact.fact_kind AS fact_kind,
    NULLIF(btrim(
        CASE fact.fact_kind
            WHEN 'aws_resource'                  THEN fact.payload->>'arn'
            WHEN 'gcp_cloud_resource'            THEN fact.payload->>'full_resource_name'
            WHEN 'azure_cloud_resource'          THEN fact.payload->>'arm_resource_id'
            WHEN 'cloudflare_zone' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'zone_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_zone:' || btrim(fact.payload->>'zone_id')
                END
            WHEN 'cloudflare_dns_record' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'zone_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'record_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_dns_record:' || btrim(fact.payload->>'zone_id') || '/' || btrim(fact.payload->>'record_id')
                END
            WHEN 'cloudflare_waf_ruleset' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'ruleset_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_waf_ruleset:' || btrim(fact.payload->>'ruleset_id')
                END
            WHEN 'cloudflare_zero_trust_tunnel' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'tunnel_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_zero_trust_tunnel:' || btrim(fact.payload->>'tunnel_id')
                END
            WHEN 'cloudflare_access_app' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'app_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_access_app:' || btrim(fact.payload->>'app_id')
                END
            WHEN 'cloudflare_logpush_job' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'job_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_logpush_job:' || btrim(fact.payload->>'job_id')
                END
        END
    ), '') AS raw_identity,
    fact.payload AS payload
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind IN (
      'aws_resource',
      'gcp_cloud_resource',
      'azure_cloud_resource',
      'cloudflare_zone',
      'cloudflare_dns_record',
      'cloudflare_waf_ruleset',
      'cloudflare_zero_trust_tunnel',
      'cloudflare_access_app',
      'cloudflare_logpush_job'
  )
  AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
  AND fact.is_tombstone = FALSE
  AND NULLIF(btrim(
        CASE fact.fact_kind
            WHEN 'aws_resource'                  THEN fact.payload->>'arn'
            WHEN 'gcp_cloud_resource'            THEN fact.payload->>'full_resource_name'
            WHEN 'azure_cloud_resource'          THEN fact.payload->>'arm_resource_id'
            WHEN 'cloudflare_zone' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'zone_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_zone:' || btrim(fact.payload->>'zone_id')
                END
            WHEN 'cloudflare_dns_record' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'zone_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'record_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_dns_record:' || btrim(fact.payload->>'zone_id') || '/' || btrim(fact.payload->>'record_id')
                END
            WHEN 'cloudflare_waf_ruleset' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'ruleset_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_waf_ruleset:' || btrim(fact.payload->>'ruleset_id')
                END
            WHEN 'cloudflare_zero_trust_tunnel' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'tunnel_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_zero_trust_tunnel:' || btrim(fact.payload->>'tunnel_id')
                END
            WHEN 'cloudflare_access_app' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'app_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_access_app:' || btrim(fact.payload->>'app_id')
                END
            WHEN 'cloudflare_logpush_job' THEN
                CASE WHEN NULLIF(btrim(fact.payload->>'account_id'), '') IS NOT NULL
                      AND NULLIF(btrim(fact.payload->>'job_id'), '') IS NOT NULL
                     THEN 'cloudflare:' || btrim(fact.payload->>'account_id') || ':global:cloudflare_logpush_job:' || btrim(fact.payload->>'job_id')
                END
        END
      ), '') IS NOT NULL
ORDER BY fact.fact_kind ASC, raw_identity ASC, fact.fact_id ASC
`

// listActiveTerraformStateMatchesForAWSARNsQuery joins caller-supplied AWS
// ARNs against active, non-tombstone terraform_state_resource rows via migration
// 180's partial ARN index (fact_records_terraform_state_resource_arn_idx) and
// resolves each matching state scope generation's lineage from its active
// terraform_state_snapshot fact. Keeping OFFSET 0 inside CROSS JOIN LATERAL and
// the MATERIALIZED fence before ingestion_scopes / is_tombstone filtering
// preserves the exact #7666 index-first plan across fresh or stale statistics.
const listActiveTerraformStateMatchesForAWSARNsQuery = `
WITH requested_arns AS (
    SELECT DISTINCT value AS arn
    FROM jsonb_array_elements_text($1::jsonb) AS value
    WHERE btrim(value) <> ''
),
state_arn_matches AS MATERIALIZED (
    SELECT
        aws_arn.arn         AS arn,
        state.fact_id       AS fact_id,
        state.scope_id      AS scope_id,
        state.generation_id AS generation_id,
        state.is_tombstone  AS is_tombstone,
        state.payload       AS payload
    FROM requested_arns AS aws_arn
    CROSS JOIN LATERAL (
        SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.is_tombstone, fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''
          AND fact.payload->'attributes'->>'arn' = aws_arn.arn
          AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
        OFFSET 0
    ) AS state
)
SELECT
    state.arn                                     AS arn,
    state.scope_id                                AS state_scope_id,
    state.generation_id                           AS state_generation_id,
    COALESCE(state.payload->>'address', '')       AS address,
    COALESCE(
        NULLIF(btrim(state.payload->>'type'), ''),
        NULLIF(btrim(state.payload->>'resource_type'), ''),
        ''
    )                                             AS resource_type,
    COALESCE(snap.lineage, '')                    AS lineage
FROM state_arn_matches AS state
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.generation_id
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = state.scope_id
      AND s.generation_id = state.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snap ON TRUE
WHERE state.is_tombstone = FALSE
  AND COALESCE(NULLIF(btrim(state.payload->>'mode'), ''), 'managed') = 'managed'
ORDER BY state.arn ASC, state.scope_id ASC, COALESCE(state.payload->>'address', '') ASC, state.fact_id ASC
`
