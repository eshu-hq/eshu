// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

// ListCatalogFilteredQuery lists the same bounded, browsable page of
// canonical vulnerability advisories as ListCatalogQuery, with the same
// seven parameters in the same order ($1 severity, $2 ecosystem, $3 query
// prefix, $4 kev_only, $5 cursor cvss, $6 cursor key, $7 page limit), for
// pages where at least one content filter is active. The store routes
// unfiltered pages (all of severity, ecosystem, and query empty with
// kev_only false) to ListCatalogQuery unchanged, so the unfiltered path
// keeps its exact text and plan.
//
// The only shape delta from ListCatalogQuery is the catalog_candidate_keys
// CTE plus one IN guard per UNION ALL leg. Each active filter contributes
// a candidate advisory-key set through a narrow discovery branch over the
// single leg that owns the filtered column (severity from the cve leg,
// ecosystem from the affected_package leg, KEV presence from the
// known_exploited leg, id/package/purl prefixes from the cve and
// affected_package legs); branches for inactive filters are constant-folded
// away at plan time. A key survives only when every active filter vouches
// for it (HAVING COUNT(DISTINCT tag) over one tag per filter family), and
// each aggregation leg keeps only rows whose advisory_key is a surviving
// candidate. The grouped output, spine identity, FILTERed aggregates,
// newest-copy keep predicate, outer filter, keyset cursor, ordering, and
// LIMIT are identical, so surviving groups aggregate their full row sets
// and page bytes match ListCatalogQuery exactly.
//
// Soundness notes (why the prefilter is a superset that the legs and the
// outer WHERE trim to the exact answer):
//
//   - Discovery omits the GHSA keep predicate on purpose: a key whose only
//     matching rows are superseded copies stays a candidate, and the legs'
//     keep predicate plus the outer WHERE still drop it. A missing key
//     would be a wrong page; an extra key is just grouped and filtered.
//   - Severity discovery matches any cve-leg row with the label, while the
//     outer filter reads the highest-cvss cve row's label: a surviving
//     group always has at least that row, so its key is always discovered.
//   - Ecosystem discovery folds case and trims exactly like the leg
//     projection, so any row that can land in the outer ecosystems array
//     vouches for its key.
//   - KEV discovery requires a non-blank cve_id on a known_exploited row,
//     mirroring the kev aggregate's bool_or(kind + cve_id IS NOT NULL). The
//     discovered key is computed over that same row, so it is the group's
//     key by construction.
//   - Query-prefix discovery trims before folding case exactly like the
//     aggregated arrays (which store trimmed values), so a prefix that
//     matches an array element always matches the raw payload too.
//   - The keyset cursor ($5/$6 over post-aggregation cvss_score) stays in
//     the outer WHERE. Pushing it into the legs would move page
//     boundaries because cvss_score only exists after aggregation.
//
// What this does NOT fix: the unfiltered first page still aggregates the
// whole corpus (the store keeps routing it to ListCatalogQuery). The
// prefilter only bounds selective filtered pages: the GROUP BY, the
// per-group ARRAY(DISTINCT ...) dedup sorts, and the per-row keep-predicate
// probes all scale with the surviving candidate groups instead of the
// corpus. Name the unfiltered cost wherever this query is cited (#11492).
const ListCatalogFilteredQuery = `WITH ` + advisoryGHSANewestCopyCTE + `catalog_candidate_keys AS (
    SELECT advisory_key FROM (
        SELECT
            UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) AS advisory_key,
            1 AS tag
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $1 <> ''
          AND fact.fact_kind = 'vulnerability.cve'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND LOWER(TRIM(COALESCE(fact.payload->>'severity_label', ''))) = LOWER($1)
        UNION ALL
        SELECT
            UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) AS advisory_key,
            2 AS tag
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $2 <> ''
          AND fact.fact_kind = 'vulnerability.affected_package'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND LOWER(TRIM(fact.payload->>'ecosystem') COLLATE "C") COLLATE "default" = LOWER(($2) COLLATE "C") COLLATE "default"
        UNION ALL
        SELECT
            UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) AS advisory_key,
            3 AS tag
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $4
          AND fact.fact_kind = 'vulnerability.known_exploited'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND NULLIF(TRIM(fact.payload->>'cve_id'), '') IS NOT NULL
        UNION ALL
        SELECT
            UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) AS advisory_key,
            4 AS tag
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $3 <> ''
          AND fact.fact_kind = 'vulnerability.cve'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND (
                UPPER(TRIM(COALESCE(
                    NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                    NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                    NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
                ))) LIKE UPPER($3) || '%'
                OR UPPER(TRIM(COALESCE(fact.payload->>'cve_id', ''))) LIKE UPPER($3) || '%'
                OR UPPER(TRIM(COALESCE(fact.payload->>'ghsa_id', ''))) LIKE UPPER($3) || '%'
              )
        UNION ALL
        SELECT
            UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) AS advisory_key,
            4 AS tag
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON fact.scope_id = scope.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $3 <> ''
          AND fact.fact_kind = 'vulnerability.affected_package'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'supply_chain'
          AND generation.status = 'active'
          AND (
                LOWER(TRIM(COALESCE(fact.payload->>'package_id', ''))) LIKE LOWER($3) || '%'
                OR LOWER(TRIM(COALESCE(fact.payload->>'purl', ''))) LIKE LOWER($3) || '%'
              )
    ) AS hits
    GROUP BY advisory_key
    HAVING COUNT(DISTINCT tag) = (($1 <> '')::int + ($2 <> '')::int + ($4)::int + ($3 <> '')::int)
),
vuln_facts AS (
    SELECT
        UPPER(TRIM(COALESCE(
            NULLIF(TRIM(fact.payload->>'cve_id'), ''),
            NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
            NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
        ))) AS advisory_key,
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
        NULLIF(TRIM(fact.payload->>'purl'), '') AS purl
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
      -- Newest GHSA copy (#10464): an older window copy's facts leave the
      -- group whole, so only the winning copy aggregates.
      AND ` + advisoryGHSACopyKeepPredicate + `
      -- Candidate-key guard (#11492): on filtered pages only rows of
      -- vouched groups reach the rollup; unfiltered pages keep every row.
      AND (
            ($1 = '' AND $2 = '' AND $3 = '' AND $4 = FALSE)
            OR UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) IN (SELECT advisory_key FROM catalog_candidate_keys)
          )
    UNION ALL
    SELECT
        UPPER(TRIM(COALESCE(
            NULLIF(TRIM(fact.payload->>'cve_id'), ''),
            NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
            NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
        ))) AS advisory_key,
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
        NULLIF(TRIM(fact.payload->>'purl'), '') AS purl
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.affected_package'
      AND fact.is_tombstone = FALSE
      AND fact.domain_family = 'supply_chain'
      AND generation.status = 'active'
      -- Newest GHSA copy (#10464): packages follow the winning copy, with
      -- the winner-packageless fallback inside the predicate.
      AND ` + advisoryGHSACopyKeepPredicate + `
      -- Candidate-key guard (#11492): on filtered pages only rows of
      -- vouched groups reach the rollup; unfiltered pages keep every row.
      AND (
            ($1 = '' AND $2 = '' AND $3 = '' AND $4 = FALSE)
            OR UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) IN (SELECT advisory_key FROM catalog_candidate_keys)
          )
    UNION ALL
    SELECT
        UPPER(TRIM(COALESCE(
            NULLIF(TRIM(fact.payload->>'cve_id'), ''),
            NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
            NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
        ))) AS advisory_key,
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
        NULLIF(TRIM(fact.payload->>'purl'), '') AS purl
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON fact.scope_id = scope.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'vulnerability.known_exploited'
      AND fact.is_tombstone = FALSE
      AND fact.domain_family = 'supply_chain'
      AND generation.status = 'active'
      -- Candidate-key guard (#11492): on filtered pages only rows of
      -- vouched groups reach the rollup; unfiltered pages keep every row.
      -- The KEV leg carries no newest-copy predicate, matching
      -- ListCatalogQuery.
      AND (
            ($1 = '' AND $2 = '' AND $3 = '' AND $4 = FALSE)
            OR UPPER(TRIM(COALESCE(
                NULLIF(TRIM(fact.payload->>'cve_id'), ''),
                NULLIF(TRIM(fact.payload->>'advisory_id'), ''),
                NULLIF(TRIM(fact.payload->>'ghsa_id'), '')
            ))) IN (SELECT advisory_key FROM catalog_candidate_keys)
          )
),
joined AS (
    SELECT
        advisory_key,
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
        bool_or(fact_kind = 'vulnerability.known_exploited' AND cve_id IS NOT NULL) AS kev
    FROM vuln_facts
    WHERE advisory_key IS NOT NULL
    GROUP BY advisory_key
    HAVING bool_or(fact_kind = 'vulnerability.cve')
)
SELECT
    advisory_key,
    cvss_score,
    severity_label,
    cve_id,
    ghsa_id,
    published_at,
    sources,
    ecosystems,
    package_ids,
    kev
FROM joined
WHERE ($1 = '' OR LOWER(COALESCE(severity_label, '')) = LOWER($1))
  AND ($4 = FALSE OR kev = TRUE)
  AND (
        $2 = ''
        OR EXISTS (
            SELECT 1 FROM unnest(ecosystems) AS e WHERE e = LOWER(($2) COLLATE "C") COLLATE "default"
        )
      )
  AND (
        $3 = ''
        OR advisory_key LIKE UPPER($3) || '%'
        OR UPPER(COALESCE(cve_id, '')) LIKE UPPER($3) || '%'
        OR UPPER(COALESCE(ghsa_id, '')) LIKE UPPER($3) || '%'
        OR EXISTS (
            SELECT 1 FROM unnest(package_ids) AS p WHERE LOWER(p) LIKE LOWER($3) || '%'
        )
        OR EXISTS (
            SELECT 1 FROM unnest(purls) AS u WHERE LOWER(u) LIKE LOWER($3) || '%'
        )
      )
  AND (
        $6 = ''
        OR cvss_score < $5
        OR (cvss_score = $5 AND advisory_key > $6)
      )
ORDER BY cvss_score DESC, advisory_key ASC
LIMIT $7
`
