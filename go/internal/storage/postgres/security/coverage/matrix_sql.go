// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

const (
	// MaxAttemptsPerScope caps the number of active matrix-service
	// aws_service_attempt facts processed per scope (SQL fetches
	// MaxAttemptsPerScope+1 to detect per-scope truncation).
	MaxAttemptsPerScope = 64

	maxWarningSummaryBytes = 240
)

// ActiveMatrixScopedSQL reads active-generation aws_service_attempt and
// aws_warning facts for canonical coverage-matrix services (guardduty,
// securityhub, inspector2 / legacy inspector, config) across a scoped caller's
// granted scope_ids ($1), with optional account_id ($2) and region ($3)
// filters, bounded by $4 = MaxScopes+1, $5 = MaxScopes,
// $6 = MaxAttemptsPerScope+1, and $7 = MaxWarningsPerScope+1.
// Anchored on ingestion_scopes_pkey and fact_records_scope_generation_idx, and
// reads strictly the minimal column set granted to eshu_api_impact_read.
const ActiveMatrixScopedSQL = `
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
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($2 = '' OR split_part(s.scope_id, ':', 2) = $2)
      AND ($3 = '' OR split_part(s.scope_id, ':', 3) IN ($3, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $4
),
bounded_scopes AS MATERIALIZED (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $5
)
SELECT
    'attempt' AS row_kind,
    bs.scope_id,
    COALESCE(a.account_id, '') AS account_id,
    COALESCE(a.account_name, '') AS account_name,
    COALESCE(a.region, '') AS region,
    COALESCE(a.service_kind, '') AS service_kind,
    COALESCE(a.attempt_outcome, '') AS attempt_outcome,
    a.observed_at,
    '' AS warning_kind,
    '' AS effect,
    '' AS error_code,
    '' AS operation,
    '' AS stream,
    '' AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'account_name' AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'outcome' AS attempt_outcome,
        fr.observed_at
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_service_attempt'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $6
) AS a ON TRUE
UNION ALL
SELECT
    'warning' AS row_kind,
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.account_name, '') AS account_name,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    '' AS attempt_outcome,
    w.observed_at,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    COALESCE(w.message, '') AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        COALESCE(NULLIF(BTRIM(COALESCE(fr.payload->>'account_name', '')), ''), fr.payload->'attributes'->>'account_name', '') AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.observed_at,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream,
        LEFT(COALESCE(fr.payload->>'message', ''), 240) AS message
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $7
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', NULL::timestamptz, '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $5
`

// ActiveMatrixByAccountSQL reads active-generation aws_service_attempt and
// aws_warning facts for an unscoped caller filtering by account_id ($1) and
// optional region ($2), bounded by $3 = MaxScopes+1, $4 = MaxScopes,
// $5 = MaxAttemptsPerScope+1, and $6 = MaxWarningsPerScope+1.
// Anchored on ingestion_scopes_aws_account_region_idx and
// fact_records_scope_generation_idx.
const ActiveMatrixByAccountSQL = `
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
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($2 = '' OR split_part(s.scope_id, ':', 3) IN ($2, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $3
),
bounded_scopes AS MATERIALIZED (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $4
)
SELECT
    'attempt' AS row_kind,
    bs.scope_id,
    COALESCE(a.account_id, '') AS account_id,
    COALESCE(a.account_name, '') AS account_name,
    COALESCE(a.region, '') AS region,
    COALESCE(a.service_kind, '') AS service_kind,
    COALESCE(a.attempt_outcome, '') AS attempt_outcome,
    a.observed_at,
    '' AS warning_kind,
    '' AS effect,
    '' AS error_code,
    '' AS operation,
    '' AS stream,
    '' AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'account_name' AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'outcome' AS attempt_outcome,
        fr.observed_at
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_service_attempt'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $5
) AS a ON TRUE
UNION ALL
SELECT
    'warning' AS row_kind,
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.account_name, '') AS account_name,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    '' AS attempt_outcome,
    w.observed_at,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    COALESCE(w.message, '') AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        COALESCE(NULLIF(BTRIM(COALESCE(fr.payload->>'account_name', '')), ''), fr.payload->'attributes'->>'account_name', '') AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.observed_at,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream,
        LEFT(COALESCE(fr.payload->>'message', ''), 240) AS message
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $6
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', NULL::timestamptz, '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $4
`

// ActiveMatrixAllSQL reads active-generation aws_service_attempt and
// aws_warning facts across active AWS scopes for an unscoped caller without an
// account_id filter, with optional region ($1), bounded by $2 = MaxScopes+1,
// $3 = MaxScopes, $4 = MaxAttemptsPerScope+1, and $5 = MaxWarningsPerScope+1.
// Anchored on ingestion_scopes_source_idx and
// fact_records_scope_generation_idx.
const ActiveMatrixAllSQL = `
WITH candidate_scopes AS MATERIALIZED (
    SELECT
        s.scope_id,
        s.active_generation_id
    FROM ingestion_scopes AS s
    WHERE s.source_system = 'aws'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
      AND s.active_generation_id <> ''
      AND LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')
      AND ($1 = '' OR split_part(s.scope_id, ':', 3) IN ($1, 'aws-global'))
    ORDER BY s.scope_id ASC
    LIMIT $2
),
bounded_scopes AS MATERIALIZED (
    SELECT scope_id, active_generation_id
    FROM candidate_scopes
    LIMIT $3
)
SELECT
    'attempt' AS row_kind,
    bs.scope_id,
    COALESCE(a.account_id, '') AS account_id,
    COALESCE(a.account_name, '') AS account_name,
    COALESCE(a.region, '') AS region,
    COALESCE(a.service_kind, '') AS service_kind,
    COALESCE(a.attempt_outcome, '') AS attempt_outcome,
    a.observed_at,
    '' AS warning_kind,
    '' AS effect,
    '' AS error_code,
    '' AS operation,
    '' AS stream,
    '' AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        fr.payload->>'account_name' AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.payload->>'outcome' AS attempt_outcome,
        fr.observed_at
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_service_attempt'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $4
) AS a ON TRUE
UNION ALL
SELECT
    'warning' AS row_kind,
    bs.scope_id,
    COALESCE(w.account_id, '') AS account_id,
    COALESCE(w.account_name, '') AS account_name,
    COALESCE(w.region, '') AS region,
    COALESCE(w.service_kind, '') AS service_kind,
    '' AS attempt_outcome,
    w.observed_at,
    COALESCE(w.warning_kind, '') AS warning_kind,
    COALESCE(w.effect, '') AS effect,
    COALESCE(w.error_code, '') AS error_code,
    COALESCE(w.operation, '') AS operation,
    COALESCE(w.stream, '') AS stream,
    COALESCE(w.message, '') AS message,
    FALSE AS scopes_truncated
FROM bounded_scopes AS bs
JOIN LATERAL (
    SELECT
        fr.payload->>'account_id' AS account_id,
        COALESCE(NULLIF(BTRIM(COALESCE(fr.payload->>'account_name', '')), ''), fr.payload->'attributes'->>'account_name', '') AS account_name,
        fr.payload->>'region' AS region,
        fr.payload->>'service_kind' AS service_kind,
        fr.observed_at,
        fr.payload->>'warning_kind' AS warning_kind,
        fr.payload->'attributes'->>'effect' AS effect,
        fr.payload->'attributes'->>'error_code' AS error_code,
        fr.payload->'attributes'->>'operation' AS operation,
        fr.payload->'attributes'->>'stream' AS stream,
        LEFT(COALESCE(fr.payload->>'message', ''), 240) AS message
    FROM fact_records AS fr
    WHERE fr.scope_id = bs.scope_id
      AND fr.generation_id = bs.active_generation_id
      AND fr.fact_kind = 'aws_warning'
      AND fr.is_tombstone = FALSE
      AND LOWER(BTRIM(COALESCE(fr.payload->>'service_kind', ''))) IN ('guardduty', 'securityhub', 'inspector2', 'inspector', 'config')
    ORDER BY fr.observed_at DESC, fr.fact_id ASC
    LIMIT $5
) AS w ON TRUE
UNION ALL
SELECT '', '', '', '', '', '', '', NULL::timestamptz, '', '', '', '', '', '', TRUE
WHERE (SELECT COUNT(*) FROM candidate_scopes) > $3
`
