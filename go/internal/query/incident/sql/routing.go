// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

// ListDeclaredPagerDutyRoutingQuery lists declared PagerDuty routing for one
// service. $3/$4 carry the caller's repository and scope grants as text
// arrays (#11852): the grant filters BEFORE the limit so out-of-grant rows
// cannot fill the LIMIT window and hide in-grant rows from a scoped caller.
// Empty arrays read as unscoped, so unscoped callers bind empty and see every
// row.
const ListDeclaredPagerDutyRoutingQuery = `
SELECT
    entity_id,
    repo_id,
    relative_path,
    entity_name,
    start_line,
    end_line,
    metadata
FROM content_entities
WHERE entity_type = 'PagerDutyDeclaration'
  AND metadata->>'source_class' = 'declared'
  AND lower(coalesce(metadata->>'service_name', '')) = lower($1)
  AND (
    (COALESCE(cardinality($3::text[]), 0) = 0 AND COALESCE(cardinality($4::text[]), 0) = 0)
    OR (
      repo_id <> ''
      AND (repo_id = ANY($3::text[]) OR repo_id = ANY($4::text[]))
    )
  )
ORDER BY repo_id ASC, relative_path ASC, start_line ASC, entity_id ASC
LIMIT $2
`

// ListAppliedPagerDutyRoutingQuery lists applied PagerDuty routing for one service.
const ListAppliedPagerDutyRoutingQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'incident_routing.applied_pagerduty_resource'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'resource_class' = 'service'
  AND (
    ($1 <> '' AND fact.payload->>'provider_object_id' = $1)
    OR ($2 <> '' AND fact.payload->>'name_fingerprint' = $2)
  )
ORDER BY fact.scope_id ASC, fact.observed_at DESC, fact.fact_id ASC
LIMIT $3
`

// ListObservedPagerDutyRoutingQuery lists observed PagerDuty routing for one
// service. $4 carries the incident anchor's PagerDuty scope for scoped callers
// (#11852) so the scope filter applies BEFORE the limit and out-of-scope
// rows cannot fill the LIMIT window; unscoped callers bind "" and see every
// scope.
const ListObservedPagerDutyRoutingQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'incident_routing.observed_pagerduty_service'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
    ($1 <> '' AND fact.payload->>'service_id' = $1)
    OR ($1 <> '' AND fact.payload->>'provider_object_id' = $1)
    OR ($2 <> '' AND fact.payload->>'name_fingerprint' = $2)
  )
  AND ($4 = '' OR fact.scope_id = $4)
ORDER BY fact.scope_id ASC, fact.observed_at DESC, fact.fact_id ASC
LIMIT $3
`

// ListRoutingCoverageWarningsQuery lists routing coverage warnings for one scope.
const ListRoutingCoverageWarningsQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'incident_routing.coverage_warning'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.scope_id = $1
  AND (
    ($2 <> '' AND fact.payload->>'provider_object_id' = $2)
    OR ($2 <> '' AND fact.payload->>'service_id' = $2)
    OR (
      coalesce(fact.payload->>'provider_object_id', '') = ''
      AND coalesce(fact.payload->>'service_id', '') = ''
      AND fact.payload->>'resource_class' IN ('service', 'unknown')
      AND lower(coalesce(fact.payload->>'reason', '')) LIKE '%permission%'
    )
  )
ORDER BY fact.scope_id ASC, fact.observed_at DESC, fact.fact_id ASC
LIMIT $3
`
