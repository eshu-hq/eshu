// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

// ListServiceCatalogOperationalLinksQuery lists operational links for one service URL.
const ListServiceCatalogOperationalLinksQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'service_catalog.operational_link'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'url' = $1
ORDER BY fact.fact_id ASC
LIMIT $2
`

// ListKubernetesCorrelationsByImageQuery lists Kubernetes correlations for one
// image. $4/$5 carry the caller's repository and scope grants as text arrays
// (#11852, mirrors the Kubernetes store scoped predicate): the grant filters
// BEFORE the limit so out-of-grant rows cannot fill the LIMIT window and hide
// in-grant rows from a scoped caller. Empty arrays read as unscoped, so
// unscoped callers bind empty and see every row.
const ListKubernetesCorrelationsByImageQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'reducer_kubernetes_correlation'
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    ($1 <> '' AND fact.payload->>'source_digest' = $1)
    OR ($2 <> '' AND fact.payload->>'image_ref' = $2)
  )
  AND fact.payload->>'outcome' IN ('exact', 'derived', 'ambiguous')
  AND (
    (COALESCE(cardinality($4::text[]), 0) = 0 AND COALESCE(cardinality($5::text[]), 0) = 0)
    OR fact.scope_id = ANY($4::text[])
    OR fact.scope_id = ANY($5::text[])
  )
ORDER BY fact.fact_id ASC
LIMIT $3
`

// ListCICDRunCorrelationsByImageRefQuery lists CI/CD run correlations for one
// image reference. $3/$4 carry the caller's repository and scope grants as
// text arrays (#11852, mirrors the CI/CD store predicate on
// reducer_ci_cd_run_correlation): the grant filters BEFORE the limit so
// out-of-grant rows cannot fill the LIMIT window and hide in-grant rows from
// a scoped caller. Empty arrays read as unscoped, so unscoped callers bind
// empty and see every row.
const ListCICDRunCorrelationsByImageRefQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'reducer_ci_cd_run_correlation'
  AND fact.domain_family = 'reducer_derived'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'image_ref' = $1
  AND fact.payload->>'outcome' IN ('exact', 'derived', 'ambiguous')
  AND (
    (COALESCE(cardinality($3::text[]), 0) = 0 AND COALESCE(cardinality($4::text[]), 0) = 0)
    OR fact.payload->>'repository_id' = ANY($3::text[])
    OR fact.scope_id = ANY($4::text[])
  )
ORDER BY fact.fact_id ASC
LIMIT $2
`

// ListCICDRunsForRepositoryWindowQuery lists current CI/CD runs for one
// repository whose started_at falls inside the incident change window
// (#12978). It backs the non-container incident path: a linked repository
// with no reducer_container_image_identity (zip Lambda, Terraform stack) has
// no image to key the run correlation on, so runs are time-window candidates
// only. $2/$3 are the inclusive window bounds (NULL leaves that side open);
// runs without started_at cannot be placed in the window and are excluded.
// $5/$6 carry the caller's repository and scope grants as text arrays and
// filter BEFORE the limit (#11852 pattern); empty arrays read as unscoped.
// The repository_id equality and started_at range use
// cicd_runs_current_repository_idx (repository_id, started_at DESC).
const ListCICDRunsForRepositoryWindowQuery = `
SELECT scope_id, provider, run_id, run_attempt, fact_id,
       repository_id, workflow_name, workflow_path, event, status,
       result, branch, commit_sha, environment, url,
       started_at
FROM cicd_runs_current
WHERE repository_id = $1
  AND repository_id <> ''
  AND started_at IS NOT NULL
  AND ($2::timestamptz IS NULL OR started_at >= $2::timestamptz)
  AND ($3::timestamptz IS NULL OR started_at <= $3::timestamptz)
  AND (
    (COALESCE(cardinality($5::text[]), 0) = 0 AND COALESCE(cardinality($6::text[]), 0) = 0)
    OR repository_id = ANY($5::text[])
    OR scope_id = ANY($6::text[])
  )
ORDER BY started_at DESC, scope_id ASC, provider ASC, run_id ASC, run_attempt ASC
LIMIT $4
`
