// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

// ContractVersion is the rollup schema and projection contract version written
// into advisory_catalog_rollup_state.contract_version. Readers only route to
// advisory_catalog_rollup when the singleton state row matches this exact
// version with backfill_complete = TRUE and no higher version exists.
const ContractVersion int64 = 1

// AdvisoryKeyExprSQL computes the canonical advisory_key from one fact_records
// row aliased as fact. Shared with go/internal/query/supply/chain/advisory so
// live and rollup projections cannot diverge.
const AdvisoryKeyExprSQL = `UPPER(TRIM(COALESCE(
            NULLIF(TRIM(fact.payload->>'cve_id'), ''),
            NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
            NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
        )))`

// GHSARFC3339Pattern matches strict RFC 3339 timestamps accepted by Go's
// time.Parse(time.RFC3339). Pinned byte-for-byte against
// advisory.AdvisoryGHSARFC3339Pattern.
const GHSARFC3339Pattern = `^[0-9]{4}-[0-9]{2}-[0-9]{2}T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`

// GHSACopyNormExprSQL names one GHSA advisory record's copy stream the way the
// reducer and live catalog query key it.
const GHSACopyNormExprSQL = `UPPER(TRIM(COALESCE(NULLIF(TRIM(fact.payload->>'advisory_id'), ''), NULLIF(TRIM(fact.payload->>'ghsa_id'), ''), NULLIF(TRIM(fact.payload->>'cve_id'), ''))))`

// GHSACopyModifiedExprSQL parses a GHSA copy's modified_at timestamp for
// newest-copy ranking, ranking empty or malformed timestamps NULL (oldest).
const GHSACopyModifiedExprSQL = `CASE WHEN NULLIF(TRIM(fact.payload->>'modified_at'), '') ~ '` + GHSARFC3339Pattern + `' AND pg_input_is_valid(TRIM(fact.payload->>'modified_at'), 'timestamp with time zone') THEN (TRIM(fact.payload->>'modified_at'))::timestamptz ELSE NULL END`

// GHSACopyRetractedExprSQL classifies whether a GHSA copy is retracted
// (rejected/withdrawn status or non-blank withdrawn_at).
const GHSACopyRetractedExprSQL = `COALESCE(LOWER(TRIM(fact.payload->>'status')) IN ('rejected', 'withdrawn') OR NULLIF(TRIM(fact.payload->>'withdrawn_at'), '') IS NOT NULL, FALSE)`

// GHSANewestCopyCTE elects the winning copy per advisory_norm for active
// GHSA-sourced vulnerability.cve facts. Pinned byte-for-byte against
// go/internal/query/supply/chain/advisory/ghsa_newest_copy_sql.go.
const GHSANewestCopyCTE = `ghsa_newest_copy AS (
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
              AND pkg.domain_family = 'supply_chain'
              AND pgeneration.status = 'active'
              AND LOWER(TRIM(pkg.payload->>'source')) = 'ghsa'
              AND UPPER(TRIM(COALESCE(NULLIF(TRIM(pkg.payload->>'advisory_id'), ''), NULLIF(TRIM(pkg.payload->>'ghsa_id'), ''), NULLIF(TRIM(pkg.payload->>'cve_id'), '')))) = ranked.advisory_norm
              AND pkg.scope_id = ranked.scope_id
              AND pkg.generation_id = ranked.generation_id
        ) AS winner_has_package
    FROM (
        SELECT ` + GHSACopyNormExprSQL + ` AS advisory_norm,
            fact.scope_id, fact.generation_id, fact.fact_id AS fact_id,
            ` + GHSACopyModifiedExprSQL + ` AS modified_ts,
            ` + GHSACopyRetractedExprSQL + ` AS retracted
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE fact.fact_kind = 'vulnerability.cve'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND LOWER(TRIM(fact.payload->>'source')) = 'ghsa'
    ) AS ranked
    WHERE ranked.advisory_norm IS NOT NULL
    ORDER BY ranked.advisory_norm, ranked.modified_ts DESC NULLS LAST, ranked.retracted ASC, ranked.fact_id DESC
),
`

// GHSACopyKeepPredicate keeps every fact row except a superseded GHSA copy.
// Pinned byte-for-byte against
// go/internal/query/supply/chain/advisory/ghsa_newest_copy_sql.go.
const GHSACopyKeepPredicate = `(
        fact.fact_kind NOT IN ('vulnerability.cve', 'vulnerability.affected_package')
        OR LOWER(TRIM(fact.payload->>'source')) IS DISTINCT FROM 'ghsa'
        OR ` + GHSACopyNormExprSQL + ` IS NULL
        OR (fact.scope_id, fact.generation_id) IN (
            SELECT w.scope_id, w.generation_id FROM ghsa_newest_copy AS w
            WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
        )
        OR (fact.fact_kind = 'vulnerability.affected_package'
            AND NOT EXISTS (
                SELECT 1 FROM ghsa_newest_copy AS w
                WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
            ))
        OR (fact.fact_kind = 'vulnerability.affected_package'
            AND EXISTS (
                SELECT 1 FROM ghsa_newest_copy AS w
                WHERE w.advisory_norm = ` + GHSACopyNormExprSQL + `
                  AND NOT w.winner_has_package
            ))
        OR (fact.fact_kind = 'vulnerability.affected_package'
            AND NOT EXISTS (
                SELECT 1 FROM fact_records AS own_cve
                WHERE own_cve.fact_kind = 'vulnerability.cve'
                  AND own_cve.is_tombstone = FALSE
                  AND own_cve.domain_family = 'supply_chain'
                  AND own_cve.scope_id = fact.scope_id
                  AND own_cve.generation_id = fact.generation_id
                  AND (own_cve.payload->>'source') = (fact.payload->>'source')
                  AND (own_cve.payload->>'advisory_id') = (fact.payload->>'advisory_id')
            ))
    )`

// VulnFactProjectionColumnsSQL is the exact 11-column projection list shared
// across every UNION ALL leg of vuln_facts in both ListCatalogQuery and the
// rollup recompute queries.
const VulnFactProjectionColumnsSQL = `        ` + AdvisoryKeyExprSQL + ` AS advisory_key,
        fact.fact_kind AS fact_kind,
        NULLIF(TRIM(fact.payload->>'cve_id'), '') AS cve_id,
        NULLIF(TRIM(fact.payload->>'ghsa_id'), '') AS ghsa_id,
        NULLIF(TRIM(fact.payload->>'source'), '') AS source,
        NULLIF(TRIM(fact.payload->>'severity_label'), '') AS severity_label,
        NULLIF(TRIM(fact.payload->>'published_at'), '') AS published_at,
        CASE
            WHEN (fact.payload->>'cvss_score') ~ '^[0-9]+(\.[0-9]+)?$'
            THEN (fact.payload->>'cvss_score')::numeric
            ELSE 0
        END AS cvss_score,
        NULLIF(LOWER(TRIM(fact.payload->>'ecosystem') COLLATE "C") COLLATE "default", '') AS ecosystem,
        NULLIF(TRIM(fact.payload->>'package_id'), '') AS package_id,
        NULLIF(TRIM(fact.payload->>'purl'), '') AS purl`

// JoinedAggregateColumnsSQL is the exact 11-column grouped projection shared
// by the joined CTE of ListCatalogQuery and the rollup recompute queries.
const JoinedAggregateColumnsSQL = `        advisory_key,
        MAX(cvss_score) FILTER (WHERE fact_kind = 'vulnerability.cve') AS cvss_score,
        (ARRAY_AGG(severity_label ORDER BY cvss_score DESC NULLS LAST)
            FILTER (WHERE fact_kind = 'vulnerability.cve' AND severity_label IS NOT NULL))[1] AS severity_label,
        (ARRAY_AGG(cve_id ORDER BY cve_id)
            FILTER (WHERE fact_kind = 'vulnerability.cve' AND cve_id IS NOT NULL))[1] AS cve_id,
        (ARRAY_AGG(ghsa_id ORDER BY ghsa_id)
            FILTER (WHERE fact_kind = 'vulnerability.cve' AND ghsa_id IS NOT NULL))[1] AS ghsa_id,
        (ARRAY_AGG(published_at ORDER BY published_at)
            FILTER (WHERE fact_kind = 'vulnerability.cve' AND published_at IS NOT NULL))[1] AS published_at,
        ARRAY(
            SELECT DISTINCT s
            FROM unnest(ARRAY_AGG(source) FILTER (WHERE fact_kind = 'vulnerability.cve' AND source IS NOT NULL)) AS s
            ORDER BY s
        ) AS sources,
        ARRAY(
            SELECT DISTINCT e
            FROM unnest(ARRAY_AGG(ecosystem) FILTER (WHERE fact_kind = 'vulnerability.affected_package')) AS e
            WHERE e IS NOT NULL ORDER BY e
        ) AS ecosystems,
        ARRAY(
            SELECT DISTINCT p
            FROM unnest(ARRAY_AGG(package_id) FILTER (WHERE fact_kind = 'vulnerability.affected_package')) AS p
            WHERE p IS NOT NULL ORDER BY p
        ) AS package_ids,
        ARRAY(
            SELECT DISTINCT u
            FROM unnest(ARRAY_AGG(purl) FILTER (WHERE fact_kind = 'vulnerability.affected_package')) AS u
            WHERE u IS NOT NULL ORDER BY u
        ) AS purls,
        bool_or(fact_kind = 'vulnerability.known_exploited' AND cve_id IS NOT NULL) AS kev`

// JoinedGroupByClauseSQL is the spine-identity GROUP BY / HAVING clause shared
// between ListCatalogQuery and the rollup recompute queries.
const JoinedGroupByClauseSQL = `    FROM vuln_facts
    WHERE advisory_key IS NOT NULL
    GROUP BY advisory_key
    HAVING bool_or(fact_kind = 'vulnerability.cve')`
