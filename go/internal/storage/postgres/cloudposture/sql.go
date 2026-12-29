// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// Shared scope-lock and generation watermark statements.
const (
	// lockScopeSQL serializes concurrent writers per (table_namespace, scope_id)
	// using FIPS-safe 64-bit hashtextextended (never md5).
	lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

	activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

	generationWatermarkSQL = `
SELECT observed_at
FROM scope_generations
WHERE scope_id = $1
  AND generation_id = $2`

	generationCommitFenceSQL = `
SELECT MAX(fencing_token)
FROM generation_commit_fences
WHERE generation_id = $1
  AND scope_id = $2`
)

// cloud_vulnerability_posture_current SQL statements.
//
// upsertPostureSQL seeds exposure_tier and open_internet_ports on INSERT only.
// ON CONFLICT never rewrites them: those columns belong to the exposure
// projection (PostureStore.ReconcileExposure), so a newer posture generation,
// which carries no exposure evidence, cannot clobber a projected tier.
// The upsert and prune carry the generation-aware fence (fenced.WinsSQL).
var (
	upsertPostureSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::text[],
        $26::text[], $27::text[], $28::text[], $29::text[], $30::text[],
        $31::text[], $32::text[], $33::text[], $34::text[]
    ) AS u(
        scope_id, provider, source_service, account_id, region,
        resource_type, resource_id, generation_id, fencing_token_raw, resource_arn,
        image_digest, image_tags_json, repository_name, platform, eol_status,
        exposure_tier, open_internet_ports_json, scan_status, scan_status_reason, truncated_raw,
        critical_raw, high_raw, medium_raw, low_raw, informational_raw,
        total_raw, public_exploit_raw, crit_exploit_fix_raw, fix_os_raw, fix_kernel_raw,
        fix_app_dep_raw, no_fix_raw, last_scanned_at_raw, observed_at_raw
    )
)
INSERT INTO cloud_vulnerability_posture_current (
    scope_id, provider, source_service, account_id, region,
    resource_type, resource_id, generation_id, fencing_token, resource_arn,
    image_digest, image_tags, repository_name, platform, eol_status,
    exposure_tier, open_internet_ports, scan_status, scan_status_reason, truncated,
    critical_count, high_count, medium_count, low_count, informational_count,
    total_findings_count, public_exploit_count, critical_with_exploit_and_fix_count,
    fix_os_update, fix_kernel_reboot, fix_app_dep, no_fix_yet,
    last_scanned_at, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.source_service, i.account_id, i.region,
    i.resource_type, i.resource_id, i.generation_id, i.fencing_token_raw::bigint, i.resource_arn,
    i.image_digest,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.image_tags_json::jsonb)), '{}'::text[]),
    i.repository_name, i.platform, i.eol_status,
    i.exposure_tier,
    COALESCE(ARRAY(SELECT (jsonb_array_elements_text(i.open_internet_ports_json::jsonb))::integer), '{}'::integer[]),
    i.scan_status, i.scan_status_reason, i.truncated_raw::boolean,
    i.critical_raw::bigint, i.high_raw::bigint, i.medium_raw::bigint, i.low_raw::bigint, i.informational_raw::bigint,
    i.total_raw::bigint, i.public_exploit_raw::bigint, i.crit_exploit_fix_raw::bigint,
    i.fix_os_raw::bigint, i.fix_kernel_raw::bigint, i.fix_app_dep_raw::bigint, i.no_fix_raw::bigint,
    NULLIF(i.last_scanned_at_raw, '')::timestamptz, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, source_service, account_id, region, resource_type, resource_id) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    resource_arn = EXCLUDED.resource_arn,
    image_digest = EXCLUDED.image_digest,
    image_tags = EXCLUDED.image_tags,
    repository_name = EXCLUDED.repository_name,
    platform = EXCLUDED.platform,
    eol_status = EXCLUDED.eol_status,
    scan_status = EXCLUDED.scan_status,
    scan_status_reason = EXCLUDED.scan_status_reason,
    truncated = EXCLUDED.truncated,
    critical_count = EXCLUDED.critical_count,
    high_count = EXCLUDED.high_count,
    medium_count = EXCLUDED.medium_count,
    low_count = EXCLUDED.low_count,
    informational_count = EXCLUDED.informational_count,
    total_findings_count = EXCLUDED.total_findings_count,
    public_exploit_count = EXCLUDED.public_exploit_count,
    critical_with_exploit_and_fix_count = EXCLUDED.critical_with_exploit_and_fix_count,
    fix_os_update = EXCLUDED.fix_os_update,
    fix_kernel_reboot = EXCLUDED.fix_kernel_reboot,
    fix_app_dep = EXCLUDED.fix_app_dep,
    no_fix_yet = EXCLUDED.no_fix_yet,
    last_scanned_at = EXCLUDED.last_scanned_at,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("cloud_vulnerability_posture_current.generation_id", "cloud_vulnerability_posture_current.fencing_token", "cloud_vulnerability_posture_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

	pruneAbsentPostureSQL = `
DELETE FROM cloud_vulnerability_posture_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[])
          AS k(provider, source_service, account_id, region, resource_type, resource_id)
      WHERE t.provider = k.provider
        AND t.source_service = k.source_service
        AND t.account_id = k.account_id
        AND t.region = k.region
        AND t.resource_type = k.resource_type
        AND t.resource_id = k.resource_id
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"$8", "$9", "$10", false)

	pruneAbsentPostureByWatermarkSQL = `
DELETE FROM cloud_vulnerability_posture_current AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[])
          AS k(provider, source_service, account_id, region, resource_type, resource_id)
      WHERE t.provider = k.provider
        AND t.source_service = k.source_service
        AND t.account_id = k.account_id
        AND t.region = k.region
        AND t.resource_type = k.resource_type
        AND t.resource_id = k.resource_id
  )
  AND t.observed_at < $8`
)

// cloud_vulnerability_snapshots SQL statements.
const (
	insertSnapshotsSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[]
    ) AS u(
        scope_id, snapshot_date_raw, provider, source_service, account_id,
        region, resource_type, resource_id, cve_id, package_name,
        finding_key, installed_version, fixed_version, scan_status, truncated_raw,
        resource_active_raw, severity_label, fix_available_raw, exploit_available_raw, platform,
        image_digest, generation_id, last_scanned_at_raw
    )
)
INSERT INTO cloud_vulnerability_snapshots (
    scope_id, snapshot_date, provider, source_service, account_id,
    region, resource_type, resource_id, cve_id, package_name,
    finding_key, installed_version, fixed_version, scan_status, truncated,
    resource_active, severity_label, fix_available, exploit_available, platform,
    image_digest, generation_id, last_scanned_at, captured_at
)
SELECT
    i.scope_id, i.snapshot_date_raw::date, i.provider, i.source_service, i.account_id,
    i.region, i.resource_type, i.resource_id, i.cve_id, i.package_name,
    i.finding_key, i.installed_version, i.fixed_version, i.scan_status, i.truncated_raw::boolean,
    i.resource_active_raw::boolean, i.severity_label, NULLIF(i.fix_available_raw, '')::boolean,
    NULLIF(i.exploit_available_raw, '')::boolean, i.platform,
    i.image_digest, i.generation_id, NULLIF(i.last_scanned_at_raw, '')::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, snapshot_date, provider, source_service, account_id, region, resource_type, resource_id, cve_id, package_name, finding_key) DO NOTHING`
)

// cloud_vulnerability_findings SQL statements. The upsert and prune
// carry the generation-aware fence (fenced.WinsSQL).
var (
	upsertFindingsSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::text[],
        $26::text[], $27::text[], $28::text[], $29::text[], $30::text[],
        $31::text[], $32::text[], $33::text[]
    ) AS u(
        scope_id, provider, source_service, dedup_key, finding_id,
        finding_type, title, account_id, region, resource_type,
        resource_id, resource_arn, image_digest, image_tags_json, repository_name,
        platform, cve_id, package_name, installed_version, fixed_version,
        remediation_action, severity_label, severity_score_raw, fix_available_raw, exploit_available_raw,
        epss_score_raw, record_state, archived_count_raw, first_seen_at_raw, last_seen_at_raw,
        generation_id, fencing_token_raw, observed_at_raw
    )
)
INSERT INTO cloud_vulnerability_findings (
    scope_id, provider, source_service, dedup_key, finding_id,
    finding_type, title, account_id, region, resource_type,
    resource_id, resource_arn, image_digest, image_tags, repository_name,
    platform, cve_id, package_name, installed_version, fixed_version,
    remediation_action, severity_label, severity_score, fix_available, exploit_available,
    epss_score, record_state, archived_count, first_seen_at, last_seen_at,
    generation_id, fencing_token, observed_at, updated_at
)
SELECT
    i.scope_id, i.provider, i.source_service, i.dedup_key, i.finding_id,
    i.finding_type, i.title, i.account_id, i.region, i.resource_type,
    i.resource_id, i.resource_arn, i.image_digest,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.image_tags_json::jsonb)), '{}'::text[]),
    i.repository_name,
    i.platform, i.cve_id, i.package_name, i.installed_version, i.fixed_version,
    i.remediation_action, i.severity_label, NULLIF(i.severity_score_raw, '')::double precision,
    NULLIF(i.fix_available_raw, '')::boolean, NULLIF(i.exploit_available_raw, '')::boolean,
    NULLIF(i.epss_score_raw, '')::double precision, i.record_state, i.archived_count_raw::bigint,
    NULLIF(i.first_seen_at_raw, '')::timestamptz, NULLIF(i.last_seen_at_raw, '')::timestamptz,
    i.generation_id, i.fencing_token_raw::bigint, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, provider, source_service, dedup_key) DO UPDATE SET
    finding_id = EXCLUDED.finding_id,
    finding_type = EXCLUDED.finding_type,
    title = EXCLUDED.title,
    account_id = EXCLUDED.account_id,
    region = EXCLUDED.region,
    resource_type = EXCLUDED.resource_type,
    resource_id = EXCLUDED.resource_id,
    resource_arn = EXCLUDED.resource_arn,
    image_digest = EXCLUDED.image_digest,
    image_tags = EXCLUDED.image_tags,
    repository_name = EXCLUDED.repository_name,
    platform = EXCLUDED.platform,
    cve_id = EXCLUDED.cve_id,
    package_name = EXCLUDED.package_name,
    installed_version = EXCLUDED.installed_version,
    fixed_version = EXCLUDED.fixed_version,
    remediation_action = EXCLUDED.remediation_action,
    severity_label = EXCLUDED.severity_label,
    severity_score = EXCLUDED.severity_score,
    fix_available = EXCLUDED.fix_available,
    exploit_available = EXCLUDED.exploit_available,
    epss_score = EXCLUDED.epss_score,
    record_state = EXCLUDED.record_state,
    archived_count = EXCLUDED.archived_count,
    first_seen_at = EXCLUDED.first_seen_at,
    last_seen_at = EXCLUDED.last_seen_at,
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("cloud_vulnerability_findings.generation_id", "cloud_vulnerability_findings.fencing_token", "cloud_vulnerability_findings.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

	pruneAbsentFindingsSQL = `
DELETE FROM cloud_vulnerability_findings AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[], $4::text[]) AS k(provider, source_service, dedup_key)
      WHERE t.provider = k.provider
        AND t.source_service = k.source_service
        AND t.dedup_key = k.dedup_key
  )
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"$5", "$6", "$7", false) + `
  AND ($8::text[] IS NULL OR t.source_service = ANY($8::text[]))`

	pruneAbsentFindingsByWatermarkSQL = `
DELETE FROM cloud_vulnerability_findings AS t
WHERE t.scope_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM UNNEST($2::text[], $3::text[], $4::text[]) AS k(provider, source_service, dedup_key)
      WHERE t.provider = k.provider
        AND t.source_service = k.source_service
        AND t.dedup_key = k.dedup_key
  )
  AND t.observed_at < $5
  AND ($6::text[] IS NULL OR t.source_service = ANY($6::text[]))`
)
