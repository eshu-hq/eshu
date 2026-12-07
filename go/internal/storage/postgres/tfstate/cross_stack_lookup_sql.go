// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

const (
	defaultCrossStackLookupLimit = 500
	defaultCrossStackMaxRows     = 10000
)

const (
	// crossStackARNProbeSQL mirrors migration 180's partial ARN index lateral
	// probe without filtering mode='managed', so both mode='data' lookups and
	// module-prefixed managed resources are surfaced in one indexed pass.
	// fact.is_tombstone is filtered in the outer WHERE after preserving the
	// migration 180 lateral index predicate, and snapshot lineage is recovered
	// from the active terraform_state_snapshot fact.
	crossStackARNProbeSQL = `
WITH requested_arns AS MATERIALIZED (
    SELECT DISTINCT btrim(arn) AS arn
    FROM unnest($1::text[]) AS t(arn)
    WHERE btrim(arn) <> ''
),
arn_matches AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.is_tombstone,
        fact.payload
    FROM requested_arns AS aws_arn
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.is_tombstone,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''
          AND fact.payload->'attributes'->>'arn' = aws_arn.arn
        OFFSET 0
    ) AS fact
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM arn_matches AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.scope_kind = 'state_snapshot'
 AND scope.active_generation_id IS NOT NULL
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
WHERE generation.status = 'active'
  AND fact.is_tombstone = FALSE
  AND ($3::text = '' OR (fact.scope_id, fact.fact_id) > ($3::text, $4::text))
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $2
`

	// crossStackIDAndAnchorSQL probes the partial GIN index
	// fact_records_tfstate_resource_anchor_keys_v1_idx (migrations 453-454)
	// via LATERAL + OFFSET 0 so active state resources match ID/name/anchor
	// keys across state scopes without scanning fact_records sequentially.
	crossStackIDAndAnchorSQL = `
WITH probe_keys AS MATERIALIZED (
    SELECT keys
    FROM (
        SELECT array_agg(DISTINCT k) AS keys
        FROM (
            SELECT 'v:' || btrim(v) AS k
            FROM unnest($1::text[]) AS t(v)
            WHERE btrim(v) <> ''
            UNION ALL
            SELECT 'a:' || btrim(h) AS k
            FROM unnest($2::text[]) AS t(h)
            WHERE btrim(h) <> ''
        ) AS u
        WHERE octet_length(k) <= 2048
    ) AS agg
    WHERE keys IS NOT NULL
      AND COALESCE(array_length(keys, 1), 0) > 0
),
active_state_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.scope_kind = 'state_snapshot'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
),
matched_facts AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM probe_keys AS p
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND fact.is_tombstone = FALSE
          AND COALESCE(fact.payload->>'type', '') <> 'terraform_remote_state'
          AND eshu_tfstate_resource_anchor_keys_v1(fact.payload) && p.keys
        OFFSET 0
    ) AS fact
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM matched_facts AS fact
JOIN active_state_scopes AS active
  ON active.scope_id = fact.scope_id
 AND active.generation_id = fact.generation_id
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
WHERE ($4::text = '' OR (fact.scope_id, fact.fact_id) > ($4::text, $5::text))
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $3
`

	// crossStackTagStateResourcesSQL probes the partial B-tree index
	// fact_records_terraform_state_managed_type_idx (migration 455) per
	// normalized candidate resource type via LATERAL + OFFSET 0.
	crossStackTagStateResourcesSQL = `
WITH requested_types AS MATERIALIZED (
    SELECT DISTINCT lower(btrim(t)) AS resource_type
    FROM unnest($1::text[]) AS u(t)
    WHERE btrim(t) <> ''
),
active_state_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.scope_kind = 'state_snapshot'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
),
matched_facts AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM requested_types AS req
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND fact.is_tombstone = FALSE
          AND COALESCE(fact.payload->>'mode', '') = 'managed'
          AND lower(btrim(COALESCE(fact.payload->>'type', ''))) = req.resource_type
        OFFSET 0
    ) AS fact
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM matched_facts AS fact
JOIN active_state_scopes AS active
  ON active.scope_id = fact.scope_id
 AND active.generation_id = fact.generation_id
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
WHERE ($3::text = '' OR (fact.scope_id, fact.fact_id) > ($3::text, $4::text))
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $2
`

	crossStackTagObservationsSQL = `
WITH requested_generations AS MATERIALIZED (
    SELECT g.scope_id, g.generation_id
    FROM unnest($1::text[], $2::text[]) AS g(scope_id, generation_id)
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.payload
FROM requested_generations AS req
JOIN fact_records AS fact
  ON fact.scope_id = req.scope_id
 AND fact.generation_id = req.generation_id
 AND fact.fact_kind = 'terraform_state_tag_observation'
 AND fact.is_tombstone = FALSE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	crossStackRemoteStateSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
JOIN fact_records AS fact
  ON fact.scope_id = scope.scope_id
 AND fact.generation_id = scope.active_generation_id
 AND fact.fact_kind = 'terraform_state_resource'
 AND fact.is_tombstone = FALSE
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
WHERE scope.scope_id = ANY($1::text[])
  AND scope.scope_kind = 'state_snapshot'
  AND scope.active_generation_id IS NOT NULL
  AND generation.status = 'active'
  AND COALESCE(fact.payload->>'mode', '') = 'data'
  AND COALESCE(fact.payload->>'type', '') = 'terraform_remote_state'
  AND ($3::text = '' OR (fact.scope_id, fact.fact_id) > ($3::text, $4::text))
ORDER BY fact.scope_id ASC, fact.fact_id ASC
LIMIT $2
`

	listRemoteStateDataSourcesForCommitQuery = `
SELECT
    fact.payload->'parsed_file_data'->'terraform_data_sources' AS terraform_data_sources
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_data_sources') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_data_sources')
        ELSE 0
      END > 0
ORDER BY fact.fact_id ASC
`
)
