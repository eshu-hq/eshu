// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation

// lockScopeSQL serializes writers of one scope in
// security_alert_reconciliations_current without colliding with other tables'
// advisory lock namespaces.
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('security_alert_reconciliations_current|' || $1, 0))`

// activeGenerationSQL reads the scope's recorded active generation inside the
// scope lock so late retries of superseded generations are skipped whole.
const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

// upsertBatchSQL batch-upserts scalar reconciliation rows via UNNEST. Array
// columns cve_ids and ghsa_ids arrive as JSON string arrays and decode into
// TEXT[] inside PostgreSQL, avoiding multi-dimensional array binding issues.
const upsertBatchSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[],
        $2::text[],
        $3::text[],
        $4::text[],
        $5::text[],
        $6::text[],
        $7::text[],
        $8::text[],
        $9::text[],
        $10::text[],
        $11::text[],
        $12::text[],
        $13::text[],
        $14::text[],
        $15::text[],
        $16::text[],
        $17::text[],
        $18::text[]
    ) AS u(
        scope_id,
        generation_id,
        fact_id,
        provider,
        provider_alert_id,
        provider_alert_number,
        provider_repository_id,
        payload_scope_id,
        repository_id,
        package_id,
        provider_state,
        reconciliation_status,
        source_freshness,
        collection_coverage_state,
        cve_ids_json,
        ghsa_ids_json,
        observed_at_raw,
        ingested_at_raw
    )
)
INSERT INTO security_alert_reconciliations_current (
    scope_id,
    generation_id,
    fact_id,
    provider,
    provider_alert_id,
    provider_alert_number,
    provider_repository_id,
    payload_scope_id,
    repository_id,
    package_id,
    provider_state,
    reconciliation_status,
    source_freshness,
    collection_coverage_state,
    cve_ids,
    ghsa_ids,
    observed_at,
    ingested_at,
    updated_at
)
SELECT
    i.scope_id,
    i.generation_id,
    i.fact_id,
    i.provider,
    i.provider_alert_id,
    i.provider_alert_number,
    i.provider_repository_id,
    i.payload_scope_id,
    i.repository_id,
    i.package_id,
    i.provider_state,
    i.reconciliation_status,
    i.source_freshness,
    i.collection_coverage_state,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.cve_ids_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.ghsa_ids_json::jsonb)), '{}'::text[]),
    i.observed_at_raw::timestamptz,
    i.ingested_at_raw::timestamptz,
    NOW()
FROM input AS i
ON CONFLICT (scope_id, generation_id, fact_id) DO UPDATE SET
    provider = EXCLUDED.provider,
    provider_alert_id = EXCLUDED.provider_alert_id,
    provider_alert_number = EXCLUDED.provider_alert_number,
    provider_repository_id = EXCLUDED.provider_repository_id,
    payload_scope_id = EXCLUDED.payload_scope_id,
    repository_id = EXCLUDED.repository_id,
    package_id = EXCLUDED.package_id,
    provider_state = EXCLUDED.provider_state,
    reconciliation_status = EXCLUDED.reconciliation_status,
    source_freshness = EXCLUDED.source_freshness,
    collection_coverage_state = EXCLUDED.collection_coverage_state,
    cve_ids = EXCLUDED.cve_ids,
    ghsa_ids = EXCLUDED.ghsa_ids,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    updated_at = NOW()`

// pruneSupersededGenerationsSQL removes older generations' rows for one scope
// without touching sibling partitions or partial writes of the active
// generation. Served by the leading scope_id prefix of the primary key.
const pruneSupersededGenerationsSQL = `
DELETE FROM security_alert_reconciliations_current
WHERE scope_id = $1
  AND generation_id <> $2`
