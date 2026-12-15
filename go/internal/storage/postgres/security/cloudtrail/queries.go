// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

const (
	// MaxScopes caps the number of active AWS scopes inspected per request.
	MaxScopes = 2000
	// MaxRowsPerScope caps the number of active aws_cloudtrail_activity_summary
	// facts read per scope (SQL fetches MaxRowsPerScope+1 to detect truncation).
	MaxRowsPerScope = 64
)

// ActiveSummariesScopedSQL reads active-generation
// aws_cloudtrail_activity_summary rows for a scoped caller's granted scope_ids
// ($1), with optional account_id ($2), region ($3), finding_uid ($4),
// anchor_kind ($5), anchor_value ($6), bounded by $7 = MaxScopes+1,
// $8 = MaxScopes, $9 = MaxRowsPerScope+1.
const ActiveSummariesScopedSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.scope_id = ANY($1::text[])
      AND s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($2 = '' OR split_part(s.scope_id, ':', 2) = $2)
      AND ($3 = '' OR split_part(s.scope_id, ':', 3) IN ($3, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $7
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $8
)
SELECT
    bs.scope_id,
    bs.active_generation_id,
    r.fact_id,
    r.observed_at,
    r.payload,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.fact_id,
        fr.observed_at,
        fr.payload
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_cloudtrail_activity_summary'
      AND fr.is_tombstone = FALSE
      AND ($2 = '' OR fr.payload->>'account_id' = $2)
      AND ($3 = '' OR fr.payload->>'region' = $3)
      AND ($4 = '' OR fr.payload->>'anchor_finding_uid' = $4)
      AND ($5 = '' OR fr.payload->>'anchor_kind' = $5)
      AND ($6 = '' OR fr.payload->>'anchor_value' = $6)
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $9
) AS r ON TRUE
UNION ALL
SELECT '', '', '', NOW(), '{}'::jsonb, TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $8
`

// ActiveSummariesByAccountSQL reads active-generation
// aws_cloudtrail_activity_summary rows for an unscoped caller filtering by
// account_id ($1), optional region ($2), finding_uid ($3), anchor_kind ($4),
// anchor_value ($5), bounded by $6 = MaxScopes+1, $7 = MaxScopes,
// $8 = MaxRowsPerScope+1.
const ActiveSummariesByAccountSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND split_part(s.scope_id, ':', 2) = $1
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($2 = '' OR split_part(s.scope_id, ':', 3) IN ($2, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $6
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $7
)
SELECT
    bs.scope_id,
    bs.active_generation_id,
    r.fact_id,
    r.observed_at,
    r.payload,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.fact_id,
        fr.observed_at,
        fr.payload
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_cloudtrail_activity_summary'
      AND fr.is_tombstone = FALSE
      AND fr.payload->>'account_id' = $1
      AND ($2 = '' OR fr.payload->>'region' = $2)
      AND ($3 = '' OR fr.payload->>'anchor_finding_uid' = $3)
      AND ($4 = '' OR fr.payload->>'anchor_kind' = $4)
      AND ($5 = '' OR fr.payload->>'anchor_value' = $5)
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $8
) AS r ON TRUE
UNION ALL
SELECT '', '', '', NOW(), '{}'::jsonb, TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $7
`

// ActiveSummariesAllSQL reads active-generation
// aws_cloudtrail_activity_summary rows for an unscoped caller without an
// account_id filter, with optional region ($1), finding_uid ($2),
// anchor_kind ($3), anchor_value ($4), bounded by $5 = MaxScopes+1,
// $6 = MaxScopes, $7 = MaxRowsPerScope+1.
const ActiveSummariesAllSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($1 = '' OR split_part(s.scope_id, ':', 3) IN ($1, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $5
),
bounded_scopes AS (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $6
)
SELECT
    bs.scope_id,
    bs.active_generation_id,
    r.fact_id,
    r.observed_at,
    r.payload,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.fact_id,
        fr.observed_at,
        fr.payload
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_cloudtrail_activity_summary'
      AND fr.is_tombstone = FALSE
      AND ($1 = '' OR fr.payload->>'region' = $1)
      AND ($2 = '' OR fr.payload->>'anchor_finding_uid' = $2)
      AND ($3 = '' OR fr.payload->>'anchor_kind' = $3)
      AND ($4 = '' OR fr.payload->>'anchor_value' = $4)
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $7
) AS r ON TRUE
UNION ALL
SELECT '', '', '', NOW(), '{}'::jsonb, TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $6
`

// LookupPermissionDeniedScopedSQL probes active-generation aws_warning rows
// for warning_kind='permission_denied' and attributes->>'operation'='LookupEvents'
// across a scoped caller's granted scope_ids ($1), optional account_id ($2) and
// region ($3), bounded by $4 = MaxScopes.
const LookupPermissionDeniedScopedSQL = `
WITH bounded_scopes AS (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.scope_id = ANY($1::text[])
      AND s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($2 = '' OR split_part(s.scope_id, ':', 2) = $2)
      AND ($3 = '' OR split_part(s.scope_id, ':', 3) IN ($3, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $4
)
SELECT 1
FROM bounded_scopes AS bs
WHERE EXISTS (
    SELECT 1
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND fr.payload->>'warning_kind' = 'permission_denied'
      AND fr.payload->'attributes'->>'operation' = 'LookupEvents'
      AND ($2 = '' OR fr.payload->>'account_id' = $2)
      AND ($3 = '' OR fr.payload->>'region' = $3)
)
LIMIT 1
`

// LookupPermissionDeniedByAccountSQL probes active-generation LookupEvents
// permission_denied warnings for an unscoped caller filtering by account_id
// ($1) and optional region ($2), bounded by $3 = MaxScopes.
const LookupPermissionDeniedByAccountSQL = `
WITH bounded_scopes AS (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND split_part(s.scope_id, ':', 2) = $1
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($2 = '' OR split_part(s.scope_id, ':', 3) IN ($2, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $3
)
SELECT 1
FROM bounded_scopes AS bs
WHERE EXISTS (
    SELECT 1
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND fr.payload->>'warning_kind' = 'permission_denied'
      AND fr.payload->'attributes'->>'operation' = 'LookupEvents'
      AND fr.payload->>'account_id' = $1
      AND ($2 = '' OR fr.payload->>'region' = $2)
)
LIMIT 1
`

// LookupPermissionDeniedAllSQL probes active-generation LookupEvents
// permission_denied warnings for an unscoped caller without an account_id
// filter, optional region ($1), bounded by $2 = MaxScopes.
const LookupPermissionDeniedAllSQL = `
WITH bounded_scopes AS (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND ($1 = '' OR split_part(s.scope_id, ':', 3) IN ($1, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $2
)
SELECT 1
FROM bounded_scopes AS bs
WHERE EXISTS (
    SELECT 1
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND fr.payload->>'warning_kind' = 'permission_denied'
      AND fr.payload->'attributes'->>'operation' = 'LookupEvents'
      AND ($1 = '' OR fr.payload->>'region' = $1)
)
LIMIT 1
`
