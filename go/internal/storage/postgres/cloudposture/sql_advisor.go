// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// cloud_trusted_advisor_checks_current & cloud_trusted_advisor_resources_current SQL statements.
// The upserts and prunes carry the generation-aware fence (fenced.WinsSQL).
var (
	upsertTAChecksSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[]
    ) AS u(
        scope_id, provider, dedup_key, account_id, region,
        check_id, recommendation_arn, name, status, source,
        aws_service, category, pillars_json, description, recommended_action,
        error_count_raw, warning_count_raw, ok_count_raw, suppressed_count_raw, console_url,
        last_updated_at_raw, generation_id, fencing_token_raw, observed_at_raw
    )
)
INSERT INTO cloud_trusted_advisor_checks_current (
    scope_id, provider, dedup_key, account_id, region,
    check_id, recommendation_arn, name, status, source,
    aws_service, category, pillars, description, recommended_action,
    error_count, warning_count, ok_count, suppressed_count, console_url,
    last_updated_at, generation_id, fencing_token, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.dedup_key, i.account_id, i.region,
    i.check_id, i.recommendation_arn, i.name, i.status, i.source,
    i.aws_service, i.category,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.pillars_json::jsonb)), '{}'::text[]),
    i.description, i.recommended_action,
    i.error_count_raw::bigint, i.warning_count_raw::bigint, i.ok_count_raw::bigint, i.suppressed_count_raw::bigint,
    i.console_url, NULLIF(i.last_updated_at_raw, '')::timestamptz,
    i.generation_id, i.fencing_token_raw::bigint, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, dedup_key) DO UPDATE SET
    account_id = EXCLUDED.account_id,
    region = EXCLUDED.region,
    check_id = EXCLUDED.check_id,
    recommendation_arn = EXCLUDED.recommendation_arn,
    name = EXCLUDED.name,
    status = EXCLUDED.status,
    source = EXCLUDED.source,
    aws_service = EXCLUDED.aws_service,
    category = EXCLUDED.category,
    pillars = EXCLUDED.pillars,
    description = EXCLUDED.description,
    recommended_action = EXCLUDED.recommended_action,
    error_count = EXCLUDED.error_count,
    warning_count = EXCLUDED.warning_count,
    ok_count = EXCLUDED.ok_count,
    suppressed_count = EXCLUDED.suppressed_count,
    console_url = EXCLUDED.console_url,
    last_updated_at = EXCLUDED.last_updated_at,
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("cloud_trusted_advisor_checks_current.generation_id", "cloud_trusted_advisor_checks_current.fencing_token", "cloud_trusted_advisor_checks_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

	pruneAbsentTAChecksSQL = `
DELETE FROM cloud_trusted_advisor_checks_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, dedup_key)
      WHERE t.provider = k.provider
        AND t.dedup_key = k.dedup_key
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"$4", "$5", "$6", false)

	pruneAbsentTAChecksByWatermarkSQL = `
DELETE FROM cloud_trusted_advisor_checks_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, dedup_key)
      WHERE t.provider = k.provider
        AND t.dedup_key = k.dedup_key
  )
  AND t.observed_at < $4`

	upsertTAResourcesSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[]
    ) AS u(
        scope_id, provider, dedup_key, account_id, region,
        check_id, recommendation_arn, resource_id, target_resource_id, resource_type,
        resource_arn, status, source, aws_service, exclusion_status,
        is_excluded_raw, correlation_anchors_json, metadata_json, last_updated_at_raw,
        generation_id, fencing_token_raw, observed_at_raw
    )
)
INSERT INTO cloud_trusted_advisor_resources_current (
    scope_id, provider, dedup_key, account_id, region,
    check_id, recommendation_arn, resource_id, target_resource_id, resource_type,
    resource_arn, status, source, aws_service, exclusion_status,
    is_excluded, correlation_anchors, metadata, last_updated_at,
    generation_id, fencing_token, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.dedup_key, i.account_id, i.region,
    i.check_id, i.recommendation_arn, i.resource_id, i.target_resource_id, i.resource_type,
    i.resource_arn, i.status, i.source, i.aws_service, i.exclusion_status,
    i.is_excluded_raw::boolean,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.correlation_anchors_json::jsonb)), '{}'::text[]),
    i.metadata_json::jsonb, NULLIF(i.last_updated_at_raw, '')::timestamptz,
    i.generation_id, i.fencing_token_raw::bigint, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, dedup_key) DO UPDATE SET
    account_id = EXCLUDED.account_id,
    region = EXCLUDED.region,
    check_id = EXCLUDED.check_id,
    recommendation_arn = EXCLUDED.recommendation_arn,
    resource_id = EXCLUDED.resource_id,
    target_resource_id = EXCLUDED.target_resource_id,
    resource_type = EXCLUDED.resource_type,
    resource_arn = EXCLUDED.resource_arn,
    status = EXCLUDED.status,
    source = EXCLUDED.source,
    aws_service = EXCLUDED.aws_service,
    exclusion_status = EXCLUDED.exclusion_status,
    is_excluded = EXCLUDED.is_excluded,
    correlation_anchors = EXCLUDED.correlation_anchors,
    metadata = EXCLUDED.metadata,
    last_updated_at = EXCLUDED.last_updated_at,
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("cloud_trusted_advisor_resources_current.generation_id", "cloud_trusted_advisor_resources_current.fencing_token", "cloud_trusted_advisor_resources_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

	pruneAbsentTAResourcesSQL = `
DELETE FROM cloud_trusted_advisor_resources_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, dedup_key)
      WHERE t.provider = k.provider
        AND t.dedup_key = k.dedup_key
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"$4", "$5", "$6", false)

	pruneAbsentTAResourcesByWatermarkSQL = `
DELETE FROM cloud_trusted_advisor_resources_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, dedup_key)
      WHERE t.provider = k.provider
        AND t.dedup_key = k.dedup_key
  )
  AND t.observed_at < $4`
)

// cloud_account_metadata_current SQL statements. The upsert and prune
// carry the generation-aware fence (fenced.WinsSQL).
var (
	upsertAccountMetadataSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[]
    ) AS u(
        scope_id, provider, account_id, alias, environment,
        org_unit_id, org_unit_path, status, tags_json, generation_id,
        fencing_token_raw, observed_at_raw
    )
)
INSERT INTO cloud_account_metadata_current (
    scope_id, provider, account_id, alias, environment,
    org_unit_id, org_unit_path, status, tags, generation_id,
    fencing_token, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.account_id, i.alias, i.environment,
    i.org_unit_id, i.org_unit_path, i.status, i.tags_json::jsonb, i.generation_id,
    i.fencing_token_raw::bigint, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, account_id) DO UPDATE SET
    alias = EXCLUDED.alias,
    environment = EXCLUDED.environment,
    org_unit_id = EXCLUDED.org_unit_id,
    org_unit_path = EXCLUDED.org_unit_path,
    status = EXCLUDED.status,
    tags = EXCLUDED.tags,
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("cloud_account_metadata_current.generation_id", "cloud_account_metadata_current.fencing_token", "cloud_account_metadata_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

	pruneAbsentAccountMetadataSQL = `
DELETE FROM cloud_account_metadata_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, account_id)
      WHERE t.provider = k.provider
        AND t.account_id = k.account_id
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"$4", "$5", "$6", false)

	pruneAbsentAccountMetadataByWatermarkSQL = `
DELETE FROM cloud_account_metadata_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[]) AS k(provider, account_id)
      WHERE t.provider = k.provider
        AND t.account_id = k.account_id
  )
  AND t.observed_at < $4`
)
