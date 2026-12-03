// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

const legacy11942ArgoCDGeneratorConfigFactRecordsQuery = `WITH candidate_scopes AS (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    JOIN unnest($1::text[]) AS target(repo_id)
      ON scope.scope_id = 'git-repository-scope:' || target.repo_id
    UNION
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id NOT LIKE 'git-repository-scope:%'
      AND (scope.scope_kind IN ('repository', '') OR scope.scope_kind IS NULL)
),
config_repo_generations AS MATERIALIZED (
    SELECT
        scope.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id,
        kinds.fact_kind
    FROM candidate_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
    CROSS JOIN (VALUES ('content'::text), ('file'::text)) AS kinds(fact_kind)
    WHERE COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
)
SELECT
    fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
    fact.stable_fact_key, fact.schema_version, fact.collector_kind,
    fact.fencing_token, fact.source_confidence, fact.source_system,
    fact.source_fact_key, COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''), fact.observed_at,
    fact.is_tombstone, fact.payload
FROM config_repo_generations AS latest
JOIN fact_records AS fact
  ON fact.scope_id = latest.scope_id
 AND fact.generation_id = latest.generation_id
 AND fact.fact_kind = latest.fact_kind
WHERE fact.fact_kind IN ('content', 'file')
  AND fact.payload->>'repo_id' = ANY($1)
  AND (
        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
      )
ORDER BY fact.observed_at ASC, fact.fact_id ASC`

// indexedBearingReadQuery projects the exact (scope_id, generation_id) set
// that LoadArgoCDBearingPartitions returns by combining the indexed fast path
// with the unindexed legacy fallback arm, so Postgres EXCEPT ALL compares it
// directly against legacy and delta-effective oracles.
const indexedBearingReadQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id, generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id AND latest.generation_id = requested.generation_id
LEFT JOIN argocd_manifest_scope_index AS idx
  ON idx.scope_id = requested.scope_id AND idx.generation_id = requested.generation_id
WHERE latest.generation_id IS NOT NULL
  AND (
    idx.has_argocd_manifest IS TRUE
    OR (
      idx.scope_id IS NULL
      AND EXISTS (
        SELECT 1
        FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
        CROSS JOIN LATERAL (
          SELECT 1 FROM fact_records AS fact
          WHERE fact.scope_id = requested.scope_id
            AND fact.generation_id = requested.generation_id
            AND fact.fact_kind = kinds.fact_kind
            AND (
              lower(fact.payload::text) LIKE '%argoproj.io%'
              OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0)
              OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0)
              OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
            )
          LIMIT 1
        ) AS matched
      )
    )
  )`

// deltaEffectiveBearingOracleQuery evaluates the effective generation (own
// generation OR resolved #7797 base full generation for deltas) directly from
// fact_records.
const deltaEffectiveBearingOracleQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id, generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id AND latest.generation_id = requested.generation_id
JOIN scope_generations AS g
  ON g.scope_id = requested.scope_id AND g.generation_id = requested.generation_id
LEFT JOIN LATERAL (
    SELECT base.generation_id
    FROM scope_generations AS base
    WHERE g.is_delta
      AND COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), '')) <> ''
      AND base.scope_id = g.scope_id
      AND base.is_delta = FALSE
      AND base.activated_at IS NOT NULL
      AND base.status IN ('active', 'completed', 'superseded')
      AND base.source_commit_sha = COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''))
    ORDER BY (base.status IN ('active', 'completed')) DESC, base.ingested_at DESC, base.generation_id DESC
    LIMIT 1
) AS resolved_base ON TRUE
WHERE latest.generation_id IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM unnest(ARRAY[requested.generation_id, resolved_base.generation_id]::text[]) AS gens(gen_id)
    CROSS JOIN unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
    CROSS JOIN LATERAL (
      SELECT 1 FROM fact_records AS fact
      WHERE gens.gen_id IS NOT NULL
        AND fact.scope_id = requested.scope_id
        AND fact.generation_id = gens.gen_id
        AND fact.fact_kind = kinds.fact_kind
        AND (
          lower(fact.payload::text) LIKE '%argoproj.io%'
          OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0)
          OR (jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array' AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0)
          OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
        )
      LIMIT 1
    ) AS matched
  )`
