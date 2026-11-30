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
