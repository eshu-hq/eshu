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
// Each fact_records lookup is isolated inside a single-table AS MATERIALIZED
// CTE that probes fact_records_vuln_advisory_key_active_idx or
// fact_records_vuln_ghsa_norm_active_idx one key/norm at a time through an
// OFFSET 0 LATERAL subquery before joining ingestion_scopes and
// scope_generations (#11857). The MATERIALIZED boundary stops Postgres from
// reordering the join into an active-scope scan when expression-index
// statistics are absent (e.g. right after CREATE INDEX CONCURRENTLY), and the
// OFFSET 0 LATERAL keeps single-key equality selectivity so 1,000-key custom
// plans never fall back to a broad fact_kind bitmap scan via scalararraysel.
// Its vuln_facts projection, GHSA newest-copy election/keep semantics, and
// joined aggregates match ListCatalogQuery.
const RecomputeKeysQuery = `WITH target_keys AS MATERIALIZED (
    SELECT DISTINCT advisory_key
    FROM unnest($1::text[]) AS t(advisory_key)
    WHERE advisory_key IS NOT NULL AND advisory_key <> ''
),
target_key_facts AS MATERIALIZED (
    SELECT
        fact.fact_kind,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM target_keys AS tk
    CROSS JOIN LATERAL (
        SELECT
            fact.fact_kind,
            fact.scope_id,
            fact.generation_id,
            fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
          AND fact.is_tombstone = FALSE
          AND ` + AdvisoryKeyExprSQL + ` = tk.advisory_key
        OFFSET 0
    ) AS fact
),
target_active_facts AS MATERIALIZED (
    SELECT
        fact.fact_kind,
        fact.scope_id,
        fact.generation_id,
        fact.payload
    FROM target_key_facts AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
),
target_ghsa_norms AS MATERIALIZED (
    SELECT DISTINCT ` + GHSACopyNormExprSQL + ` AS advisory_norm
    FROM target_active_facts AS fact
    WHERE fact.fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
      AND ` + GHSACopyNormExprSQL + ` IS NOT NULL
),
target_ghsa_raw AS MATERIALIZED (
    SELECT
        fact.scope_id,
        fact.generation_id,
        fact.fact_id,
        fact.raw_source,
        fact.raw_advisory_id,
        fact.advisory_norm,
        fact.modified_ts,
        fact.retracted
    FROM target_ghsa_norms AS tn
    CROSS JOIN LATERAL (
        SELECT
            fact.scope_id,
            fact.generation_id,
            fact.fact_id,
            fact.payload->>'source' AS raw_source,
            fact.payload->>'advisory_id' AS raw_advisory_id,
            ` + GHSACopyNormExprSQL + ` AS advisory_norm,
            ` + GHSACopyModifiedExprSQL + ` AS modified_ts,
            ` + GHSACopyRetractedExprSQL + ` AS retracted
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'vulnerability.cve'
          AND fact.is_tombstone = FALSE
          AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
          AND ` + GHSACopyNormExprSQL + ` = tn.advisory_norm
        OFFSET 0
    ) AS fact
),
target_ghsa_cves AS MATERIALIZED (
    SELECT
        fact.scope_id,
        fact.generation_id,
        fact.fact_id,
        fact.raw_source,
        fact.raw_advisory_id,
        fact.advisory_norm,
        fact.modified_ts,
        fact.retracted
    FROM target_ghsa_raw AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
),
ghsa_newest_copy AS (
    SELECT DISTINCT ON (ranked.advisory_norm) ranked.advisory_norm, ranked.scope_id, ranked.generation_id,
        EXISTS (
            SELECT 1 FROM fact_records AS pkg
            WHERE pkg.fact_kind = 'vulnerability.affected_package'
              AND pkg.is_tombstone = FALSE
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
