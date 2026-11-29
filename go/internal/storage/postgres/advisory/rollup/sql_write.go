// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

// UpsertRollupBatchSQL upserts a sorted JSONB batch of rollup rows using an
// IS DISTINCT FROM guard so unchanged rows avoid heap churn.
const UpsertRollupBatchSQL = `INSERT INTO advisory_catalog_rollup (
    advisory_key, cvss_score, severity_label, cve_id, ghsa_id,
    published_at, sources, ecosystems, package_ids, kev, materialized_at
)
SELECT
    t.advisory_key,
    t.cvss_score,
    t.severity_label,
    t.cve_id,
    t.ghsa_id,
    t.published_at,
    COALESCE(t.sources, ARRAY[]::text[]),
    COALESCE(t.ecosystems, ARRAY[]::text[]),
    COALESCE(t.package_ids, ARRAY[]::text[]),
    COALESCE(t.kev, FALSE),
    now()
FROM jsonb_to_recordset($1::jsonb) AS t(
    advisory_key text,
    cvss_score numeric,
    severity_label text,
    cve_id text,
    ghsa_id text,
    published_at text,
    sources text[],
    ecosystems text[],
    package_ids text[],
    kev boolean
)
ORDER BY t.advisory_key ASC
ON CONFLICT (advisory_key) DO UPDATE SET
    cvss_score = EXCLUDED.cvss_score,
    severity_label = EXCLUDED.severity_label,
    cve_id = EXCLUDED.cve_id,
    ghsa_id = EXCLUDED.ghsa_id,
    published_at = EXCLUDED.published_at,
    sources = EXCLUDED.sources,
    ecosystems = EXCLUDED.ecosystems,
    package_ids = EXCLUDED.package_ids,
    kev = EXCLUDED.kev,
    materialized_at = EXCLUDED.materialized_at
WHERE (
    advisory_catalog_rollup.cvss_score,
    advisory_catalog_rollup.severity_label,
    advisory_catalog_rollup.cve_id,
    advisory_catalog_rollup.ghsa_id,
    advisory_catalog_rollup.published_at,
    advisory_catalog_rollup.sources,
    advisory_catalog_rollup.ecosystems,
    advisory_catalog_rollup.package_ids,
    advisory_catalog_rollup.kev
) IS DISTINCT FROM (
    EXCLUDED.cvss_score,
    EXCLUDED.severity_label,
    EXCLUDED.cve_id,
    EXCLUDED.ghsa_id,
    EXCLUDED.published_at,
    EXCLUDED.sources,
    EXCLUDED.ecosystems,
    EXCLUDED.package_ids,
    EXCLUDED.kev
)`

// DeleteStalePackagesSQL removes package search tokens for keys in $1 that are
// no longer present in the desired ($2 advisory_key, $3 token_lower) pairs.
const DeleteStalePackagesSQL = `DELETE FROM advisory_catalog_rollup_packages AS p
WHERE p.advisory_key = ANY($1)
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[]) AS desired(advisory_key, token_lower)
      WHERE desired.advisory_key = p.advisory_key
        AND desired.token_lower = p.token_lower
  )`

// InsertPackagesSQL inserts desired (advisory_key, token_lower) pairs in key
// order, skipping existing rows.
const InsertPackagesSQL = `INSERT INTO advisory_catalog_rollup_packages (advisory_key, token_lower)
SELECT advisory_key, token_lower
FROM unnest($1::text[], $2::text[]) AS desired(advisory_key, token_lower)
ORDER BY advisory_key ASC, token_lower ASC
ON CONFLICT DO NOTHING`

// DeleteStaleScopeKeysSQL removes reverse scope-key entries for keys in $1 that
// are no longer in the desired ($2 scope_id, $3 advisory_key) pairs.
const DeleteStaleScopeKeysSQL = `DELETE FROM advisory_catalog_rollup_scope_keys AS sk
WHERE sk.advisory_key = ANY($1)
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[]) AS desired(scope_id, advisory_key)
      WHERE desired.scope_id = sk.scope_id
        AND desired.advisory_key = sk.advisory_key
  )`

// InsertScopeKeysSQL inserts desired (scope_id, advisory_key) pairs in primary
// key order, skipping existing rows.
const InsertScopeKeysSQL = `INSERT INTO advisory_catalog_rollup_scope_keys (scope_id, advisory_key)
SELECT scope_id, advisory_key
FROM unnest($1::text[], $2::text[]) AS desired(scope_id, advisory_key)
ORDER BY scope_id ASC, advisory_key ASC
ON CONFLICT DO NOTHING`

// DeleteRollupKeysSQL deletes non-surviving keys from advisory_catalog_rollup
// (cascading to advisory_catalog_rollup_packages and
// advisory_catalog_rollup_scope_keys).
const DeleteRollupKeysSQL = `DELETE FROM advisory_catalog_rollup
WHERE advisory_key = ANY($1)`

// DeleteStaleRollupRangeSQL deletes stale rows in the half-open interval
// ($1, $2] that are not in the surviving key array $3.
const DeleteStaleRollupRangeSQL = `DELETE FROM advisory_catalog_rollup
WHERE ($1 = '' OR advisory_key > $1)
  AND advisory_key <= $2
  AND NOT (advisory_key = ANY($3))`

// DeleteStaleRollupTailSQL deletes stale rows after the last surviving key $1
// at the end of a full sweep.
const DeleteStaleRollupTailSQL = `DELETE FROM advisory_catalog_rollup
WHERE ($1 = '' OR advisory_key > $1)`
