// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// listMultiCloudObservedResourcesForGenerationQuery returns the provider
// cloud-inventory source facts for one sealed collector generation, projecting
// each provider's native raw identity from the key its own fact kind preserves
// it under: AWS arn, GCP full_resource_name, Azure arm_resource_id. This mirrors
// listCloudInventorySourceFactsForGenerationQuery so the observed side of the
// multi-cloud drift join uses exactly the same raw-identity contract the shared
// cloud_resource_uid keyspace was admitted under. Selecting per fact kind (not a
// blind COALESCE across every provider key) prevents one provider's stray key
// from supplying a raw identity for a different provider.
//
// The scope_id + generation_id + fact_kind predicate is served by
// fact_records_scope_generation_idx (scope_id, generation_id, fact_kind,
// observed_at DESC), so the scan is index-bounded to one generation and never
// walks the whole table; a stale generation cannot leak rows into a newer
// evaluation. is_tombstone = FALSE keeps retired source facts out of the join.
const listMultiCloudObservedResourcesForGenerationQuery = `
SELECT
    fact.fact_kind AS fact_kind,
    NULLIF(btrim(
        CASE fact.fact_kind
            WHEN 'aws_resource'         THEN fact.payload->>'arn'
            WHEN 'gcp_cloud_resource'   THEN fact.payload->>'full_resource_name'
            WHEN 'azure_cloud_resource' THEN fact.payload->>'arm_resource_id'
        END
    ), '') AS raw_identity,
    fact.payload AS payload
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind IN ('aws_resource', 'gcp_cloud_resource', 'azure_cloud_resource')
  AND fact.is_tombstone = FALSE
  AND NULLIF(btrim(
        CASE fact.fact_kind
            WHEN 'aws_resource'         THEN fact.payload->>'arn'
            WHEN 'gcp_cloud_resource'   THEN fact.payload->>'full_resource_name'
            WHEN 'azure_cloud_resource' THEN fact.payload->>'arm_resource_id'
        END
      ), '') IS NOT NULL
ORDER BY fact.fact_kind ASC, raw_identity ASC, fact.fact_id ASC
`

// listActiveStateResourcesForMultiCloudIdentitiesQuery returns active
// managed terraform_state_resource facts whose provider-native identity matches
// one of the observed raw identities already loaded for the current generation.
// The JSON allowlist in $1 keeps the state scan tied to the observed
// identities in memory, while requested_identities rechecks at the database
// boundary so stale caller input cannot widen the join.
//
// Terraform stores the provider-native identity inside attributes under a
// provider-specific key (AWS arn, GCP self_link or id, Azure id). Checking
// self_link before id avoids shadowing real google_compute_* /
// google_container_* self_link URLs with short Terraform id paths
// (projects/...), while normalizing real Google API URLs
// (https://www.googleapis.com/<svc>/<ver>/<rest> and
// https://<svc>.googleapis.com/<ver>/<rest>) onto Cloud Asset Inventory
// //<svc>.googleapis.com/<rest> form so both the index key and returned
// native_identity match observed CAI full_resource_name values.
//
// To avoid scanning every active terraform_state_resource row across hundreds
// of state scopes, state_identity_matches splits into two mutually exclusive
// LATERAL arms using the #7666 OFFSET 0 + MATERIALIZED fence:
//   - GCP (//%, including normalized Google self_link URLs) and Azure
//     (/subscriptions/%, lower-folded) probe migration 441
//     (fact_records_terraform_state_resource_multicloud_identity_idx).
//   - AWS ARNs probe migration 180 (fact_records_terraform_state_resource_arn_idx).
//
// Both arms exclude tombstones and Terraform data sources (mode = 'data').
const (
	terraformStateRawMultiCloudIdentitySQL = `COALESCE(
                NULLIF(btrim(fact.payload->'attributes'->>'arn'), ''),
                NULLIF(btrim(fact.payload->'attributes'->>'self_link'), ''),
                NULLIF(btrim(fact.payload->'attributes'->>'id'), '')
            )`
	terraformStateNormalizedMultiCloudGCPIdentitySQL = `regexp_replace(
                regexp_replace(
                    ` + terraformStateRawMultiCloudIdentitySQL + `,
                    '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
                    '//\1.googleapis.com/\2'
                ),
                '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$',
                '//\1.googleapis.com/\2'
            )`
	listActiveStateResourcesForMultiCloudIdentitiesQuery = `
WITH requested_identities AS MATERIALIZED (
    SELECT DISTINCT
        btrim(value) AS identity,
        CASE
            WHEN lower(btrim(value)) LIKE '/subscriptions/%' THEN lower(btrim(value))
            ELSE btrim(value)
        END AS match_key
    FROM jsonb_array_elements_text($1::jsonb) AS value
    WHERE btrim(value) <> ''
),
state_identity_matches AS MATERIALIZED (
    SELECT
        state.fact_id         AS fact_id,
        state.scope_id        AS scope_id,
        state.generation_id   AS generation_id,
        state.payload         AS payload,
        state.native_identity AS native_identity
    FROM (
        SELECT match_key
        FROM requested_identities
        WHERE match_key LIKE '/subscriptions/%' OR match_key LIKE '//%'
    ) AS req
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload,
            ` + terraformStateNormalizedMultiCloudGCPIdentitySQL + ` AS native_identity
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND fact.is_tombstone = FALSE
          AND COALESCE(NULLIF(btrim(fact.payload->>'mode'), ''), 'managed') = 'managed'
          AND (
              lower(` + terraformStateRawMultiCloudIdentitySQL + `) LIKE '/subscriptions/%'
              OR ` + terraformStateNormalizedMultiCloudGCPIdentitySQL + ` LIKE '//%'
          )
          AND (
              CASE
                  WHEN lower(` + terraformStateRawMultiCloudIdentitySQL + `) LIKE '/subscriptions/%'
                  THEN lower(` + terraformStateRawMultiCloudIdentitySQL + `)
                  ELSE ` + terraformStateNormalizedMultiCloudGCPIdentitySQL + `
              END
          ) = req.match_key
        OFFSET 0
    ) AS state
    UNION ALL
    SELECT
        state.fact_id                      AS fact_id,
        state.scope_id                     AS scope_id,
        state.generation_id                AS generation_id,
        state.payload                      AS payload,
        state.payload->'attributes'->>'arn' AS native_identity
    FROM (
        SELECT identity
        FROM requested_identities
        WHERE NOT (match_key LIKE '/subscriptions/%' OR match_key LIKE '//%')
    ) AS req
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''
          AND fact.payload->'attributes'->>'arn' = req.identity
          AND fact.is_tombstone = FALSE
          AND COALESCE(NULLIF(btrim(fact.payload->>'mode'), ''), 'managed') = 'managed'
        OFFSET 0
    ) AS state
)
SELECT
    state.scope_id            AS state_scope_id,
    state.generation_id       AS state_generation_id,
    state.payload->>'address' AS address,
    state.native_identity     AS matched_identity,
    state.payload             AS payload
FROM state_identity_matches AS state
JOIN ingestion_scopes AS scope
  ON scope.scope_id = state.scope_id
 AND scope.active_generation_id = state.generation_id
ORDER BY state.native_identity ASC, state.scope_id ASC, state.payload->>'address' ASC, state.fact_id ASC
`
)
