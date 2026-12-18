// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sql

// ListPullRequestsByCommitQuery lists accepted pull-request merges for one
// commit. $3/$4 carry the caller's repository and scope grants as text
// arrays (#11871): the grant filters BEFORE the limit so out-of-grant rows
// cannot fill the LIMIT window and hide in-grant rows from a scoped caller.
// Empty arrays read as unscoped, so unscoped callers bind empty and see every
// row.
//
// A pull request authorizes through a live generation-fenced repository fact
// whose slug names the trigger's repository (LOWER(repo_slug) =
// LOWER(repository_full_name)) and whose repo_id or scope is in the grant.
// The slug match counts distinct repo_ids: an ambiguous slug (two live facts
// with different repo_ids) withholds the row even when the grant names one
// claimant, and a blank slug or repository name never matches.
const ListPullRequestsByCommitQuery = `
SELECT
    trigger_id,
    provider,
    repository_full_name,
    target_sha,
    pull_request_number,
    pull_request_url,
    pull_request_title
FROM webhook_refresh_triggers
WHERE provider = 'github'
  AND event_kind = 'pull_request_merged'
  AND decision = 'accepted'
  AND target_sha = $1
  AND pull_request_url <> ''
  AND (
    (COALESCE(cardinality($3::text[]), 0) = 0 AND COALESCE(cardinality($4::text[]), 0) = 0)
    OR EXISTS (
      SELECT 1
      FROM fact_records AS repofact
      JOIN ingestion_scopes AS reposcope
        ON reposcope.scope_id = repofact.scope_id
       AND reposcope.active_generation_id = repofact.generation_id
      JOIN scope_generations AS repogen
        ON repogen.scope_id = repofact.scope_id
       AND repogen.generation_id = repofact.generation_id
      WHERE repofact.fact_kind = 'repository'
        AND repofact.domain_family = 'code'
        AND repofact.is_tombstone = FALSE
        AND repogen.status = 'active'
        AND repofact.payload->>'repo_slug' <> ''
        AND webhook_refresh_triggers.repository_full_name <> ''
        AND LOWER(repofact.payload->>'repo_slug') = LOWER(webhook_refresh_triggers.repository_full_name)
      HAVING COUNT(DISTINCT repofact.payload->>'repo_id') = 1
        AND BOOL_OR(repofact.payload->>'repo_id' = ANY($3::text[]) OR reposcope.scope_id = ANY($4::text[]))
    )
  )
ORDER BY received_at ASC, trigger_id ASC
LIMIT $2
`

// ListWorkItemRecordsByKeyQuery lists work-item records for one issue key.
// $3/$4 carry the caller's repository and scope grants as text arrays
// (#11871): the grant filters BEFORE the limit so out-of-grant rows cannot
// fill the LIMIT window and hide in-grant rows from a scoped caller. Both
// arrays empty reads as unscoped, so unscoped callers bind empty and see
// every row; a scope-only grant still filters, because only a
// linked_repository_id in the repository grant authorizes a row.
//
// A record authorizes through a live same-scope, same-generation
// work_item.external_link on provider_work_item_id (never work_item_key,
// which changes when an issue moves) whose linked_repository_id is in the
// grant. A blank provider_work_item_id joins nothing.
const ListWorkItemRecordsByKeyQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'work_item.record'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'work_item_key' = $1
  AND (
    (COALESCE(cardinality($3::text[]), 0) = 0 AND COALESCE(cardinality($4::text[]), 0) = 0)
    OR EXISTS (
      SELECT 1
      FROM fact_records AS link
      WHERE link.scope_id = fact.scope_id
        AND link.generation_id = fact.generation_id
        AND link.fact_kind = 'work_item.external_link'
        AND link.domain_family = 'operations'
        AND link.is_tombstone = FALSE
        AND COALESCE(fact.payload->>'provider_work_item_id', '') <> ''
        AND link.payload->>'provider_work_item_id' = fact.payload->>'provider_work_item_id'
        AND link.payload->>'linked_repository_id' = ANY($3::text[])
    )
  )
ORDER BY fact.fact_id ASC
LIMIT $2
`

// ListWorkItemProjectMetadataByIDQuery lists work-item project metadata for one project.
const ListWorkItemProjectMetadataByIDQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'work_item.project_metadata'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'project_id' = $1
ORDER BY fact.fact_id ASC
LIMIT $2
`

// ListWorkItemStatusMetadataByIDQuery lists work-item status metadata for one status.
const ListWorkItemStatusMetadataByIDQuery = FactSelect + `
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'work_item.status_metadata'
  AND fact.domain_family = 'operations'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'status_id' = $1
ORDER BY fact.fact_id ASC
LIMIT $2
`
