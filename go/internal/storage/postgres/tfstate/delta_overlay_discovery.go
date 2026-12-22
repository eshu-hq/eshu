// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

// Delta-overlay query twins for the remaining Terraform state discovery
// readers (issue #10101, follow-up to #10006): Terragrunt remote_state
// (repo-scoped and filtered), repo-local state candidates, and filtered
// Terraform backend facts.
//
// Each constant conforms to the deriveDeltaOverlayBaseQuery shape contract
// documented in delta_overlay.go: exactly one `fact_records AS fact` branch
// carrying `AND scope.active_generation_id = fact.generation_id` and
// `AND generation.status = 'active'`, no `active_delta` alias, and `$2` left
// unbound for the candidate base generation ids. Keep each constant in
// lockstep with its active-only twin in backend_queries.go.

// ActiveTerragruntRemoteStateFactsQuery is the overlay-capable twin of
// listTerragruntRemoteStateFactsQuery (backend_queries.go). Requested repo
// ids bind at $1; candidate base generation ids bind at $2.
const ActiveTerragruntRemoteStateFactsQuery = `
WITH requested_repos AS (
    SELECT DISTINCT btrim(value) AS requested_repo_id
    FROM unnest($1::text[]) AS value
    WHERE btrim(value) <> ''
),
active_repositories AS (
    SELECT DISTINCT ON (requested.requested_repo_id)
        requested.requested_repo_id,
        repository.payload->>'repo_id' AS canonical_repo_id
    FROM requested_repos AS requested
    JOIN fact_records AS repository
      ON repository.fact_kind = 'repository'
     AND repository.source_system = 'git'
     AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
    JOIN ingestion_scopes AS repository_scope
      ON repository_scope.scope_id = repository.scope_id
     AND repository_scope.active_generation_id = repository.generation_id
     AND repository_scope.collector_kind = 'git'
    JOIN scope_generations AS repository_generation
      ON repository_generation.scope_id = repository.scope_id
     AND repository_generation.generation_id = repository.generation_id
    WHERE repository_generation.status = 'active'
      AND (
          repository.payload->>'repo_id' = requested.requested_repo_id
       OR repository.payload->>'graph_id' = requested.requested_repo_id
       OR repository.payload->>'name' = requested.requested_repo_id
       OR repository.payload->>'repo_slug' = requested.requested_repo_id
      )
    ORDER BY requested.requested_repo_id, repository.observed_at DESC, repository.fact_id DESC
)
SELECT
    active_repositories.requested_repo_id AS repo_id,
    COALESCE(repository.payload->>'local_path', '') AS repo_local_path,
    fact.payload->'parsed_file_data'->'terragrunt_remote_states' AS terragrunt_remote_states,
    fact.fact_id AS fact_id,
    fact.scope_id AS scope_id,
    fact.generation_id AS generation_id,
    fact.stable_fact_key AS stable_fact_key,
    fact.is_tombstone AS is_tombstone,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    fact.observed_at AS observed_at
FROM active_repositories
JOIN fact_records AS fact
  ON fact.payload->>'repo_id' = active_repositories.canonical_repo_id
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
 AND scope.collector_kind = 'git'
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN fact_records AS repository
  ON repository.scope_id = fact.scope_id
 AND repository.generation_id = fact.generation_id
 AND repository.fact_kind = 'repository'
 AND repository.source_system = 'git'
 AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
WHERE fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terragrunt_remote_states') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terragrunt_remote_states')
        ELSE 0
      END > 0
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
ORDER BY repo_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// ActiveTerraformStateLocalCandidateFactsQuery is the overlay-capable twin of
// listTerraformStateLocalCandidateFactsQuery (backend_queries.go). The
// candidate branch aliases fact_records AS fact so deriveDeltaOverlayBaseQuery
// derives the base predicate there. Requested repo ids bind at $1; candidate
// base generation ids bind at $2.
const ActiveTerraformStateLocalCandidateFactsQuery = `
WITH requested_repos AS (
    SELECT DISTINCT btrim(value) AS requested_repo_id
    FROM unnest($1::text[]) AS value
    WHERE btrim(value) <> ''
),
active_repositories AS (
    SELECT DISTINCT ON (requested.requested_repo_id)
        requested.requested_repo_id,
        repository.payload->>'repo_id' AS canonical_repo_id
    FROM requested_repos AS requested
    JOIN fact_records AS repository
      ON repository.fact_kind = 'repository'
     AND repository.source_system = 'git'
     AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
    JOIN ingestion_scopes AS repository_scope
      ON repository_scope.scope_id = repository.scope_id
     AND repository_scope.active_generation_id = repository.generation_id
     AND repository_scope.collector_kind = 'git'
    JOIN scope_generations AS repository_generation
      ON repository_generation.scope_id = repository.scope_id
     AND repository_generation.generation_id = repository.generation_id
    WHERE repository_generation.status = 'active'
      AND (
          repository.payload->>'repo_id' = requested.requested_repo_id
       OR repository.payload->>'graph_id' = requested.requested_repo_id
       OR repository.payload->>'name' = requested.requested_repo_id
       OR repository.payload->>'repo_slug' = requested.requested_repo_id
      )
    ORDER BY requested.requested_repo_id, repository.observed_at DESC, repository.fact_id DESC
)
SELECT
    active_repositories.requested_repo_id AS repo_id,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    COALESCE(repository.payload->>'local_path', repository.source_uri, '') AS source_uri,
    fact.fact_id AS fact_id,
    fact.scope_id AS scope_id,
    fact.generation_id AS generation_id,
    fact.stable_fact_key AS stable_fact_key,
    fact.is_tombstone AS is_tombstone,
    fact.observed_at AS observed_at
FROM active_repositories
JOIN fact_records AS fact
  ON fact.payload->>'repo_id' = active_repositories.canonical_repo_id
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
 AND scope.collector_kind = 'git'
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
JOIN fact_records AS repository
  ON repository.scope_id = fact.scope_id
 AND repository.generation_id = fact.generation_id
 AND repository.fact_kind = 'repository'
 AND repository.source_system = 'git'
 AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
WHERE fact.fact_kind = 'terraform_state_candidate'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)
ORDER BY repo_id ASC, relative_path ASC, fact.observed_at ASC, fact.fact_id ASC
`

// ActiveTerraformBackendFactsByFilterQuery is the overlay-capable twin of
// listTerraformBackendFactsByFilterQuery (backend_queries.go). Like
// ActiveTerraformBackendCanonicalQuery, the outer arm aliases
// `fact_records AS backend_fact` so deriveDeltaOverlayBaseQuery derives the
// base rule on the migration-273 hot arm (matching_backend_generations) alone,
// while the outer arm keeps the migration-276 partial-index predicate on
// backend_fact.payload and single-detoast lateral projection. Filter JSON
// binds at $1; candidate base generation ids bind at $2.
const ActiveTerraformBackendFactsByFilterQuery = `
WITH backend_filters AS (
    SELECT
        COALESCE(filter_item->>'backend_kind', '') AS backend_kind,
        COALESCE(filter_item->>'bucket', '') AS bucket,
        COALESCE(filter_item->>'key', '') AS key,
        COALESCE(filter_item->>'region', '') AS region
    FROM jsonb_array_elements($1::jsonb) AS filter_item
),
matching_backend_generations AS MATERIALIZED (
    SELECT DISTINCT
        fact.scope_id,
        fact.generation_id,
        fact.payload->>'repo_id' AS repo_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
     AND scope.collector_kind = 'git'
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'file'
      AND fact.source_system = 'git'
      AND generation.status = 'active'
      AND CASE
            WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END > 0
      AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
      AND EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
                THEN fact.payload->'parsed_file_data'->'terraform_backends'
                ELSE '[]'::jsonb
              END
          ) AS backend
          JOIN backend_filters AS filter ON true
          WHERE (filter.backend_kind = '' OR backend->>'backend_kind' = filter.backend_kind OR backend->>'name' = filter.backend_kind)
            AND (
                filter.bucket = ''
             OR backend->>'bucket' = filter.bucket
             OR backend->>'bucket' LIKE 'var.%'
             OR backend->>'bucket' LIKE 'local.%'
             OR backend->>'bucket' LIKE '%${%'
            )
            AND (
                filter.key = ''
             OR backend->>'key' = filter.key
             OR backend->>'key' LIKE 'var.%'
             OR backend->>'key' LIKE 'local.%'
             OR backend->>'key' LIKE '%${%'
            )
            AND (
                filter.region = ''
             OR backend->>'region' = filter.region
             OR backend->>'region' LIKE 'var.%'
             OR backend->>'region' LIKE 'local.%'
             OR backend->>'region' LIKE '%${%'
            )
      )
)
SELECT
    matching.repo_id AS repo_id,
    jsonb_build_object(
        'terraform_backends', COALESCE(pfd.terraform_backends, '[]'::jsonb),
        'terraform_variables', COALESCE(pfd.terraform_variables, '[]'::jsonb),
        'terraform_locals', COALESCE(pfd.terraform_locals, '[]'::jsonb)
    ) AS terraform_backend_context,
    backend_fact.fact_id AS fact_id,
    backend_fact.scope_id AS scope_id,
    backend_fact.generation_id AS generation_id,
    backend_fact.stable_fact_key AS stable_fact_key,
    backend_fact.is_tombstone AS is_tombstone,
    COALESCE(detoasted.payload->>'relative_path', '') AS relative_path,
    backend_fact.observed_at AS observed_at
FROM matching_backend_generations AS matching
JOIN fact_records AS backend_fact
  ON backend_fact.scope_id = matching.scope_id
 AND backend_fact.generation_id = matching.generation_id
 AND backend_fact.payload->>'repo_id' = matching.repo_id
CROSS JOIN LATERAL (SELECT backend_fact.payload #> '{}' AS payload OFFSET 0) AS detoasted
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(detoasted.payload) = 'object' THEN detoasted.payload ELSE NULL END
) AS top(parsed_file_data jsonb)
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(top.parsed_file_data) = 'object' THEN top.parsed_file_data ELSE NULL END
) AS pfd(terraform_backends jsonb, terraform_variables jsonb, terraform_locals jsonb)
WHERE backend_fact.fact_kind = 'file'
  AND backend_fact.source_system = 'git'
  AND backend_fact.is_tombstone = FALSE
  AND (
      CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_backends') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_backends')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_variables') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_variables')
        ELSE 0
      END
    + CASE
        WHEN jsonb_typeof(backend_fact.payload->'parsed_file_data'->'terraform_locals') = 'array'
        THEN jsonb_array_length(backend_fact.payload->'parsed_file_data'->'terraform_locals')
        ELSE 0
      END
  ) > 0
  AND (backend_fact.domain_family = 'code' OR backend_fact.domain_family IS NULL)
ORDER BY matching.repo_id ASC, backend_fact.observed_at ASC, backend_fact.fact_id ASC
`

// ActiveTerragruntRemoteStateFactsByFilterQuery is the overlay-capable twin of
// listTerragruntRemoteStateFactsByFilterQuery (backend_queries.go). Filter
// JSON binds at $1; candidate base generation ids bind at $2.
const ActiveTerragruntRemoteStateFactsByFilterQuery = `
WITH backend_filters AS (
    SELECT
        COALESCE(filter_item->>'backend_kind', '') AS backend_kind,
        COALESCE(filter_item->>'bucket', '') AS bucket,
        COALESCE(filter_item->>'key', '') AS key,
        COALESCE(filter_item->>'region', '') AS region
    FROM jsonb_array_elements($1::jsonb) AS filter_item
)
SELECT
    fact.payload->>'repo_id' AS repo_id,
    COALESCE(repository.payload->>'local_path', '') AS repo_local_path,
    fact.payload->'parsed_file_data'->'terragrunt_remote_states' AS terragrunt_remote_states,
    fact.fact_id AS fact_id,
    fact.scope_id AS scope_id,
    fact.generation_id AS generation_id,
    fact.stable_fact_key AS stable_fact_key,
    fact.is_tombstone AS is_tombstone,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    fact.observed_at AS observed_at
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
 AND scope.collector_kind = 'git'
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN fact_records AS repository
  ON repository.scope_id = fact.scope_id
 AND repository.generation_id = fact.generation_id
 AND repository.fact_kind = 'repository'
 AND repository.source_system = 'git'
 AND (repository.domain_family = 'code' OR repository.domain_family IS NULL)
WHERE fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND CASE
        WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terragrunt_remote_states') = 'array'
        THEN jsonb_array_length(fact.payload->'parsed_file_data'->'terragrunt_remote_states')
        ELSE 0
      END > 0
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
  AND EXISTS (
      SELECT 1
      FROM jsonb_array_elements(
          CASE
            WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'terragrunt_remote_states') = 'array'
            THEN fact.payload->'parsed_file_data'->'terragrunt_remote_states'
            ELSE '[]'::jsonb
          END
      ) AS remote_state
      JOIN backend_filters AS filter ON true
      WHERE (filter.backend_kind = '' OR remote_state->>'backend_kind' = filter.backend_kind OR remote_state->>'name' = filter.backend_kind)
        AND (filter.bucket = '' OR remote_state->>'bucket' = filter.bucket)
        AND (filter.key = '' OR remote_state->>'key' = filter.key)
        AND (filter.region = '' OR remote_state->>'region' = filter.region)
  )
ORDER BY repo_id ASC, fact.observed_at ASC, fact.fact_id ASC
`
