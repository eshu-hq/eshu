// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

// recomputeGHSACVEKeepPredicate keeps non-GHSA CVE rows, unattributed GHSA
// rows, and the elected winning copy per GHSA advisory_norm. Keeping Leg 1
// free of affected_package-only branches prevents Postgres from planning
// unreachable SubPlans on vulnerability.cve.
const recomputeGHSACVEKeepPredicate = `(
        LOWER(TRIM(fact.payload->>'source')) IS DISTINCT FROM 'ghsa'
        OR ` + GHSACopyNormExprSQL + ` IS NULL
        OR (fact.scope_id, fact.generation_id) IN (
            SELECT w.scope_id, w.generation_id FROM ghsa_newest_copy AS w
            WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
        )
    )`

// recomputeGHSAPackageKeepPredicate keeps every vulnerability.affected_package
// row except a superseded GHSA copy, checking own-scope CVE presence against
// the bounded target_ghsa_cves CTE instead of rescanning fact_records.
const recomputeGHSAPackageKeepPredicate = `(
        LOWER(TRIM(fact.payload->>'source')) IS DISTINCT FROM 'ghsa'
        OR ` + GHSACopyNormExprSQL + ` IS NULL
        OR (fact.scope_id, fact.generation_id) IN (
            SELECT w.scope_id, w.generation_id FROM ghsa_newest_copy AS w
            WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
        )
        OR NOT EXISTS (
            SELECT 1 FROM ghsa_newest_copy AS w
            WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
        )
        OR EXISTS (
            SELECT 1 FROM ghsa_newest_copy AS w
            WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
              AND NOT w.winner_has_package
        )
        OR NOT EXISTS (
            SELECT 1 FROM target_ghsa_cves AS own_cve
            WHERE own_cve.scope_id = fact.scope_id
              AND own_cve.generation_id = fact.generation_id
              AND own_cve.raw_source = (fact.payload->>'source')
              AND own_cve.raw_advisory_id = (fact.payload->>'advisory_id')
        )
    )`

// RecomputeKeysQuery computes the exact rollup rows, normalized package/purl
// search tokens, and contributing scope_ids for the advisory_key batch in $1.
// target_keys is materialized and joined once onto fact_records through
// fact_records_vuln_advisory_key_active_idx so both custom and generic plans
// avoid per-kind active-scan fallbacks and fact_records Seq Scan SubPlans.
// Its vuln_facts projection, GHSA newest-copy election/keep semantics, and
// joined aggregates match ListCatalogQuery.
const RecomputeKeysQuery = `WITH target_keys AS MATERIALIZED (
    SELECT DISTINCT advisory_key
    FROM unnest($1::text[]) AS t(advisory_key)
    WHERE advisory_key IS NOT NULL AND advisory_key <> ''
),
target_active_facts AS MATERIALIZED (
    SELECT
        fact.fact_kind,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM target_keys AS tk
    JOIN fact_records AS fact
      ON ` + AdvisoryKeyExprSQL + ` = tk.advisory_key
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
target_ghsa_norms AS MATERIALIZED (
    SELECT DISTINCT ` + GHSACopyNormExprSQL + ` AS advisory_norm
    FROM target_active_facts AS fact
    WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
      AND ` + GHSACopyNormExprSQL + ` IS NOT NULL
),
target_ghsa_cves AS MATERIALIZED (
    SELECT
        fact.scope_id,
        fact.generation_id,
        fact.fact_id,
        fact.payload->>'source' AS raw_source,
        fact.payload->>'advisory_id' AS raw_advisory_id,
        ` + GHSACopyNormExprSQL + ` AS advisory_norm,
        ` + GHSACopyModifiedExprSQL + ` AS modified_ts,
        ` + GHSACopyRetractedExprSQL + ` AS retracted
    FROM target_ghsa_norms AS tn
    JOIN fact_records AS fact
      ON ` + GHSACopyNormExprSQL + ` = tn.advisory_norm
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.cve'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
),
ghsa_newest_copy AS (
    SELECT DISTINCT ON (ranked.advisory_norm) ranked.advisory_norm, ranked.scope_id, ranked.generation_id,
        EXISTS (
            SELECT 1 FROM fact_records AS pkg
            JOIN ingestion_scopes AS pscope
              ON pkg.scope_id = pscope.scope_id
             AND pscope.active_generation_id = pkg.generation_id
            JOIN scope_generations AS pgeneration
              ON pgeneration.scope_id = pkg.scope_id
             AND pgeneration.generation_id = pkg.generation_id
            WHERE pkg.fact_kind = 'vulnerability.affected_package'
              AND pkg.is_tombstone = FALSE
              AND pgeneration.status = 'active'
              AND LOWER(TRIM(pkg.payload->>'source')) = 'ghsa'
              AND UPPER(TRIM(COALESCE(NULLIF(TRIM(pkg.payload->>'advisory_id'), ''), NULLIF(TRIM(pkg.payload->>'ghsa_id'), ''), NULLIF(TRIM(pkg.payload->>'cve_id'), '')))) = ranked.advisory_norm
              AND pkg.scope_id = ranked.scope_id
              AND pkg.generation_id = ranked.generation_id
        ) AS winner_has_package
    FROM target_ghsa_cves AS ranked
    WHERE ranked.advisory_norm IS NOT NULL
    ORDER BY ranked.advisory_norm, ranked.modified_ts DESC NULLS LAST, ranked.retracted ASC, ranked.fact_id DESC
),
vuln_facts AS (
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM target_active_facts AS fact
    WHERE fact.fact_kind = 'vulnerability.cve'
      AND ` + recomputeGHSACVEKeepPredicate + `
    UNION ALL
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM target_active_facts AS fact
    WHERE fact.fact_kind = 'vulnerability.affected_package'
      AND ` + recomputeGHSAPackageKeepPredicate + `
    UNION ALL
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM target_active_facts AS fact
    WHERE fact.fact_kind = 'vulnerability.known_exploited'
),
joined AS (
    SELECT
` + JoinedAggregateColumnsSQL + `,
        ARRAY(
            SELECT DISTINCT sc
            FROM unnest(ARRAY_AGG(scope_id)) AS sc
            WHERE sc IS NOT NULL ORDER BY sc
        ) AS scope_ids
` + JoinedGroupByClauseSQL + `
)
SELECT
    advisory_key,
    cvss_score::text,
    severity_label,
    cve_id,
    ghsa_id,
    published_at,
    COALESCE(sources, ARRAY[]::text[]),
    COALESCE(ecosystems, ARRAY[]::text[]),
    COALESCE(package_ids, ARRAY[]::text[]),
    COALESCE(kev, FALSE),
    ARRAY(
        SELECT DISTINCT LOWER(tok)
        FROM unnest(COALESCE(package_ids, ARRAY[]::text[]) || COALESCE(purls, ARRAY[]::text[])) AS tok
        WHERE tok IS NOT NULL AND tok <> ''
        ORDER BY LOWER(tok)
    ) AS package_tokens,
    COALESCE(scope_ids, ARRAY[]::text[])
FROM joined
ORDER BY advisory_key ASC`

// FullSweepStreamQuery computes every active rollup row with advisory_key > $1
// in ascending advisory_key order in a single pass, sharing the exact same
// GHSA newest-copy CTE, vuln_facts projection, and joined aggregates as
// ListCatalogQuery.
const FullSweepStreamQuery = `WITH ` + GHSANewestCopyCTE + `vuln_facts AS (
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.cve'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND ` + GHSACopyKeepPredicate + `
    UNION ALL
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.affected_package'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND ` + GHSACopyKeepPredicate + `
    UNION ALL
    SELECT
` + VulnFactProjectionColumnsSQL + `,
        fact.scope_id AS scope_id
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.known_exploited'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
joined AS (
    SELECT
` + JoinedAggregateColumnsSQL + `,
        ARRAY(
            SELECT DISTINCT sc
            FROM unnest(ARRAY_AGG(scope_id)) AS sc
            WHERE sc IS NOT NULL ORDER BY sc
        ) AS scope_ids
` + JoinedGroupByClauseSQL + `
)
SELECT
    advisory_key,
    cvss_score::text,
    severity_label,
    cve_id,
    ghsa_id,
    published_at,
    COALESCE(sources, ARRAY[]::text[]),
    COALESCE(ecosystems, ARRAY[]::text[]),
    COALESCE(package_ids, ARRAY[]::text[]),
    COALESCE(kev, FALSE),
    ARRAY(
        SELECT DISTINCT LOWER(tok)
        FROM unnest(COALESCE(package_ids, ARRAY[]::text[]) || COALESCE(purls, ARRAY[]::text[])) AS tok
        WHERE tok IS NOT NULL AND tok <> ''
        ORDER BY LOWER(tok)
    ) AS package_tokens,
    COALESCE(scope_ids, ARRAY[]::text[])
FROM joined
WHERE ($1 = '' OR advisory_key > $1)
ORDER BY advisory_key ASC`
