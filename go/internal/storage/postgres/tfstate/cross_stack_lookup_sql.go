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
	// The OFFSET 0 fence holds only the ARN probe predicate, so the planner always
	// prices fact_records_terraform_state_resource_arn_idx; the keyset cursor and
	// active-scope checks run just outside the fence, still inside the LATERAL
	// and before LIMIT $2, so page_matches materializes at most LIMIT $2 rows
	// before joining terraform_state_snapshot for lineage recovery. The cursor
	// must not move back inside the fence: a non-empty fact.scope_id >= $3 next
	// to fact_kind = 'terraform_state_resource' lets PostgreSQL choose a scope_id
	// B-tree leaf index and scan every resource row per requested ARN (#13803).
	crossStackARNProbeSQL = `
WITH requested_arns AS MATERIALIZED (
    SELECT DISTINCT btrim(arn) AS arn
    FROM unnest($1::text[]) AS t(arn)
    WHERE btrim(arn) <> ''
),
page_matches AS MATERIALIZED (
    SELECT
        matched.fact_id,
        matched.scope_id,
        matched.generation_id,
        matched.payload
    FROM requested_arns AS aws_arn
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM (
            SELECT
                fact.fact_id,
                fact.scope_id,
                fact.generation_id,
                fact.payload
            FROM fact_records AS fact
            WHERE fact.fact_kind = 'terraform_state_resource'
              AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''
              AND fact.payload->'attributes'->>'arn' = aws_arn.arn
              AND fact.is_tombstone = FALSE
              AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
            OFFSET 0
        ) AS fact
        JOIN ingestion_scopes AS scope
          ON scope.scope_id = fact.scope_id
         AND scope.scope_kind = 'state_snapshot'
         AND scope.active_generation_id IS NOT NULL
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE generation.status = 'active'
          AND fact.scope_id >= $3::text
          AND (fact.scope_id, fact.fact_id) > (
              $3::text,
              CASE WHEN $3::text = '' THEN '' ELSE $4::text END
          )
        ORDER BY fact.scope_id ASC, fact.fact_id ASC
        LIMIT $2
    ) AS matched
    ORDER BY matched.scope_id ASC, matched.fact_id ASC
    LIMIT $2
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM page_matches AS fact
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	// crossStackIDAndAnchorSQL probes the partial GIN index
	// fact_records_tfstate_resource_anchor_keys_v1_idx (migrations 454-455)
	// via LATERAL + OFFSET 0. The fence holds only the anchor-key probe, so the
	// planner always prices the GIN index; the keyset cursor and active-scope
	// checks run just outside the fence and before page_matches LIMIT $3, so each
	// page skips prior cursors without scanning snapshots eagerly. The cursor
	// must not move back inside the fence, for the same planner-hijack reason as
	// crossStackARNProbeSQL (#13803).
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
page_matches AS MATERIALIZED (
    SELECT
        matched.fact_id,
        matched.scope_id,
        matched.generation_id,
        matched.payload
    FROM probe_keys AS p
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_id,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM (
            SELECT
                fact.fact_id,
                fact.scope_id,
                fact.generation_id,
                fact.payload
            FROM fact_records AS fact
            WHERE fact.fact_kind = 'terraform_state_resource'
              AND fact.is_tombstone = FALSE
              AND COALESCE(fact.payload->>'type', '') <> 'terraform_remote_state'
              AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
              AND eshu_tfstate_resource_anchor_keys_v1(fact.payload) && p.keys
            OFFSET 0
        ) AS fact
        JOIN ingestion_scopes AS scope
          ON scope.scope_id = fact.scope_id
         AND scope.scope_kind = 'state_snapshot'
         AND scope.active_generation_id IS NOT NULL
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE generation.status = 'active'
          AND fact.scope_id >= $4::text
          AND (fact.scope_id, fact.fact_id) > (
              $4::text,
              CASE WHEN $4::text = '' THEN '' ELSE $5::text END
          )
        OFFSET 0
    ) AS matched
    ORDER BY matched.scope_id ASC, matched.fact_id ASC
    LIMIT $3
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM page_matches AS fact
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	// crossStackTagStateResourcesSQL probes the partial B-tree index
	// fact_records_terraform_state_managed_type_idx (migration 456) keyed on
	// (type_expr, scope_id, fact_id ASC), pushing the keyset cursor into the
	// index scan and bounding each per-type LATERAL semi-join to LIMIT $2
	// before materializing page_matches for snapshot lookup.
	crossStackTagStateResourcesSQL = `
WITH requested_types AS MATERIALIZED (
    SELECT DISTINCT lower(btrim(t)) AS resource_type
    FROM unnest($1::text[]) AS u(t)
    WHERE btrim(t) <> ''
),
page_matches AS MATERIALIZED (
    SELECT
        matched.fact_id,
        matched.scope_id,
        matched.generation_id,
        matched.payload
    FROM requested_types AS req
    CROSS JOIN LATERAL (
        SELECT
            f.fact_id,
            f.scope_id,
            f.generation_id,
            f.payload
        FROM (
            SELECT
                fact.fact_id,
                fact.scope_id,
                fact.generation_id,
                fact.payload
            FROM fact_records AS fact
            WHERE fact.fact_kind = 'terraform_state_resource'
              AND fact.is_tombstone = FALSE
              AND COALESCE(fact.payload->>'mode', '') = 'managed'
              AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
              AND lower(btrim(COALESCE(fact.payload->>'type', ''))) = req.resource_type
              AND fact.scope_id >= $3::text
              AND (fact.scope_id, fact.fact_id) > (
                  $3::text,
                  CASE WHEN $3::text = '' THEN '' ELSE $4::text END
              )
            ORDER BY fact.scope_id ASC, fact.fact_id ASC
            OFFSET 0
        ) AS f
        WHERE EXISTS (
            SELECT 1
            FROM ingestion_scopes AS scope
            JOIN scope_generations AS generation
              ON generation.scope_id = scope.scope_id
             AND generation.generation_id = scope.active_generation_id
            WHERE scope.scope_id = f.scope_id
              AND scope.scope_kind = 'state_snapshot'
              AND scope.active_generation_id IS NOT NULL
              AND scope.active_generation_id = f.generation_id
              AND generation.status = 'active'
        )
        ORDER BY f.scope_id ASC, f.fact_id ASC
        LIMIT $2
    ) AS matched
    ORDER BY matched.scope_id ASC, matched.fact_id ASC
    LIMIT $2
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM page_matches AS fact
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	// crossStackTagObservationsSQL probes the partial keyset B-tree index
	// fact_records_tfstate_tag_observation_keyset_idx (migration 457) keyed on
	// (scope_id, generation_id, fact_id) WHERE fact_kind =
	// 'terraform_state_tag_observation' AND is_tombstone = FALSE.
	// requested_generations pushes btrim(t.scope_id) >= $5::text and the
	// LATERAL seeks (scope_id = req.scope_id, generation_id = req.generation_id,
	// fact_id > CASE WHEN req.scope_id = $5::text AND $5::text <> '' THEN
	// $6::text ELSE '' END) directly into Index Cond (avoiding a two-column
	// ROW(scope_id, fact_id) comparison across the intermediate generation_id
	// key, which causes PG18 to fall back to fact_records_scope_generation_idx
	// and sort the generation).
	crossStackTagObservationsSQL = `
WITH requested_generations AS MATERIALIZED (
    SELECT
        btrim(t.scope_id) AS scope_id,
        btrim(t.generation_id) AS generation_id,
        array_agg(DISTINCT btrim(t.resource_address)) AS resource_addresses
    FROM unnest($1::text[], $2::text[], $3::text[]) AS t(scope_id, generation_id, resource_address)
    WHERE btrim(t.scope_id) <> ''
      AND btrim(t.generation_id) <> ''
      AND btrim(t.resource_address) <> ''
      AND btrim(t.scope_id) >= $5::text
    GROUP BY btrim(t.scope_id), btrim(t.generation_id)
    ORDER BY btrim(t.scope_id) ASC, btrim(t.generation_id) ASC
)
SELECT
    matched.fact_id,
    matched.scope_id,
    matched.generation_id,
    matched.payload
FROM requested_generations AS req
CROSS JOIN LATERAL (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.scope_id = req.scope_id
      AND fact.generation_id = req.generation_id
      AND fact.fact_kind = 'terraform_state_tag_observation'
      AND fact.is_tombstone = FALSE
      AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
      AND fact.fact_id > CASE WHEN req.scope_id = $5::text AND $5::text <> '' THEN $6::text ELSE '' END
      AND btrim(COALESCE(fact.payload->>'resource_address', '')) = ANY(req.resource_addresses)
    ORDER BY fact.scope_id ASC, fact.fact_id ASC
    LIMIT $4
) AS matched
ORDER BY matched.scope_id ASC, matched.fact_id ASC
LIMIT $4
`

	// crossStackRemoteStateSQL scans active state_snapshot scopes via the
	// partial index ingestion_scopes_active_state_snapshot_idx and probes
	// fact_records_scope_generation_idx (pruned to cloud_infra) for active
	// data.terraform_remote_state resources. Passing an empty $1 array scans
	// all active state_snapshot scopes without requiring prior ARN matches in
	// touchedScopes; passing a non-empty $1 array restricts to those scopes.
	crossStackRemoteStateSQL = `
WITH page_matches AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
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
     AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
    WHERE (COALESCE(array_length($1::text[], 1), 0) = 0 OR scope.scope_id = ANY($1::text[]))
      AND scope.scope_kind = 'state_snapshot'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
      AND COALESCE(fact.payload->>'mode', '') = 'data'
      AND COALESCE(fact.payload->>'type', '') = 'terraform_remote_state'
      AND scope.scope_id >= $3::text
      AND (fact.scope_id, fact.fact_id) > (
          $3::text,
          CASE WHEN $3::text = '' THEN '' ELSE $4::text END
      )
    ORDER BY fact.scope_id ASC, fact.fact_id ASC
    LIMIT $2
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    COALESCE(snapshot.lineage, '') AS lineage,
    fact.payload
FROM page_matches AS fact
LEFT JOIN LATERAL (
    SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage
    FROM fact_records AS s
    WHERE s.scope_id = fact.scope_id
      AND s.generation_id = fact.generation_id
      AND s.fact_kind = 'terraform_state_snapshot'
      AND s.is_tombstone = FALSE
      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)
    ORDER BY s.observed_at DESC, s.fact_id DESC
    LIMIT 1
) AS snapshot ON TRUE
ORDER BY fact.scope_id ASC, fact.fact_id ASC
`

	// listStateSnapshotScopeContextSQL performs a bounded primary-key lookup
	// on ingestion_scopes for pending remote-state reader scopes to recover
	// bucket/account/environment disambiguation context.
	listStateSnapshotScopeContextSQL = `
SELECT
    scope.scope_id,
    COALESCE(scope.source_key, '') AS source_key,
    COALESCE(scope.partition_key, '') AS partition_key,
    COALESCE(scope.payload, '{}'::jsonb) AS payload
FROM ingestion_scopes AS scope
WHERE scope.scope_id = ANY($1::text[])
  AND scope.scope_kind = 'state_snapshot'
ORDER BY scope.scope_id ASC
`

	// listBackendVarInputFilesForGenerationsQuery loads *.tfvars, *.tfvars.json,
	// and Terragrunt input rows for only the exact active (scope_id, generation_id)
	// pairs whose S3 backend bucket or key contains an unresolved variable
	// expression. Parser-emitted tfvars_scalar_values and terragrunt_inputs live
	// on fact_kind = 'file' (relative_path/parsed_file_data). Content facts are
	// still selected so path matching stays complete, but they contribute no
	// scalars. It seeks fact_records_scope_generation_idx inside the code
	// partition and adds no new index.
	listBackendVarInputFilesForGenerationsQuery = `
SELECT
    fact.scope_id,
    fact.generation_id,
    COALESCE(fact.payload->>'repo_id', '') AS repo_id,
    COALESCE(NULLIF(fact.payload->>'relative_path', ''), fact.payload->>'content_path', '') AS relative_path,
    CASE
      WHEN fact.fact_kind = 'file'
      THEN COALESCE((fact.payload->'parsed_file_data'->'tfvars_scalar_values')::text, '')
      ELSE ''
    END AS content,
    CASE
      WHEN fact.fact_kind = 'file'
      THEN COALESCE(fact.payload->'parsed_file_data'->'terragrunt_inputs', '[]'::jsonb)
      ELSE '[]'::jsonb
    END AS terragrunt_inputs
FROM unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)
JOIN fact_records AS fact
  ON fact.scope_id = target.scope_id
 AND fact.generation_id = target.generation_id
 AND fact.fact_kind IN ('file', 'content')
 AND fact.source_system = 'git'
 AND fact.is_tombstone = FALSE
 AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
WHERE lower(COALESCE(NULLIF(fact.payload->>'relative_path', ''), fact.payload->>'content_path', '')) LIKE '%.tfvars'
   OR lower(COALESCE(NULLIF(fact.payload->>'relative_path', ''), fact.payload->>'content_path', '')) LIKE '%.tfvars.json'
   OR (
       fact.fact_kind = 'file'
       AND CASE
             WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terragrunt_inputs') = 'array'
             THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terragrunt_inputs')
             ELSE 0
           END > 0
   )
ORDER BY fact.scope_id ASC, fact.generation_id ASC, fact.fact_id ASC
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
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
  AND CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_data_sources') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_data_sources')
        ELSE 0
      END > 0
ORDER BY fact.fact_id ASC
`
)
