// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// listSupplyChainImpactReadinessQueryScanTier is the OS-package scan tier
// of the readiness query (issues #5467, #8878, #9685): the os_package and
// scanner_worker.analysis CTEs. It lives in its own file only to keep
// readiness_postgres_query_source.go under the 500-line cap; it is
// spliced verbatim into ListReadinessQuery by readiness_postgres_query.go.
const listSupplyChainImpactReadinessQueryScanTier = `
scanner_worker_analysis_in_scope AS (
    -- Same-scope image-identity evidence across committed generations, NOT
    -- the active generation alone (issue #8878): sibling scanner tiers
    -- write generations ~0.5ms apart under one image scope, superseding
    -- the generation carrying the only analysis fact. The generation must
    -- still be committed (active or superseded) and the fact not
    -- tombstoned; the digest/image_ref anchor below bounds the read.
    SELECT fact.payload, fact.observed_at, fact.scope_id, fact.generation_id
    FROM fact_records AS fact
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    WHERE fact.fact_kind = ANY($16::text[])
      AND fact.is_tombstone = FALSE
      AND generation.status IN ('active', 'superseded')
      AND fact.domain_family = 'supply_chain'
      AND scope.collector_kind = 'scanner_worker'
),
scanner_worker_analysis AS (
    -- Present whenever a scan completed for the requested image, whether or
    -- not it found any installed OS packages. This is the "was this image
    -- ever scanned" signal (issue #5467); the scope-wide CTE above lets a
    -- superseded generation's completed scan still prove it (#8878).
    SELECT
        'scanner_worker.analysis' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM scanner_worker_analysis_in_scope
    WHERE payload->>'image_digest' IN (SELECT digest FROM target_image_digests)
       OR ($14 <> '' AND payload->>'image_reference' = $14)
),
scope_with_multiple_digests AS (
    -- Scopes whose committed analyses name more than one distinct image
    -- digest (issue #9685): scope IDs come from operator target
    -- configuration, so a rescan for a new digest lands a new generation
    -- under the SAME scope, and os_package rows carry no digest of their
    -- own. Scope-level sibling attribution is ambiguous there, so this CTE
    -- gates the scope-level fallback below to provably single-digest
    -- scopes. Analyses with no digest neither mix a scope nor resolve it.
    SELECT scope_id
    FROM scanner_worker_analysis_in_scope
    WHERE COALESCE(payload->>'image_digest', '') <> ''
    GROUP BY scope_id
    HAVING COUNT(DISTINCT payload->>'image_digest') > 1
),
scanner_worker_analysis_matched AS (
    -- Matched (scope_id, generation_id) keys from committed analyses honoring
    -- the both-anchor rule (#9691) and withholding the image_reference arm on
    -- multi-digest scopes (#9691 P1).
    SELECT DISTINCT analysis.scope_id, analysis.generation_id
    FROM scanner_worker_analysis_in_scope AS analysis
    WHERE ($12 = '' OR analysis.payload->>'image_digest' = $12)
      AND (
          analysis.payload->>'image_digest' IN (SELECT digest FROM target_image_digests)
          OR ($14 <> '' AND analysis.payload->>'image_reference' = $14
              AND NOT EXISTS (
                  SELECT 1
                  FROM scope_with_multiple_digests AS guarded
                  WHERE guarded.scope_id = analysis.scope_id
              ))
      )
),
os_package_target_generations AS (
    -- Active scanner_worker (scope_id, active_generation_id) keys anchored to
    -- matched analyses (#13146): pair-keyed first (same scope+generation,
    -- #9685) with the single-digest scope-level fallback (#8878) withheld on
    -- multi-digest scopes. Deduplicating candidate scope_id guarantees at most
    -- one probe per active scope so multiple analyses never fan out COUNT(*).
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM (
        SELECT DISTINCT matched.scope_id
        FROM scanner_worker_analysis_matched AS matched
    ) AS candidate
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = candidate.scope_id
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.collector_kind = 'scanner_worker'
      AND generation.status = 'active'
      AND (
          EXISTS (
              SELECT 1
              FROM scanner_worker_analysis_matched AS matched
              WHERE matched.scope_id = scope.scope_id
                AND matched.generation_id = scope.active_generation_id
          )
          OR NOT EXISTS (
              SELECT 1
              FROM scope_with_multiple_digests AS mixed
              WHERE mixed.scope_id = scope.scope_id
          )
      )
),
os_package_active AS (
    -- Active-generation vulnerability.os_package facts probed only for matched
    -- scanner_worker scope/generation keys behind OFFSET 0 (#13146), avoiding
    -- an all-scopes scan and eliminating OR-ed correlated EXISTS SubPlans.
    SELECT fact.payload, fact.observed_at, fact.scope_id, fact.generation_id
    FROM os_package_target_generations AS target
    CROSS JOIN LATERAL (
        SELECT fact.payload, fact.observed_at, fact.scope_id, fact.generation_id
        FROM fact_records AS fact
        WHERE fact.scope_id = target.scope_id
          AND fact.generation_id = target.generation_id
          AND fact.fact_kind = 'vulnerability.os_package'
          AND fact.fact_kind = ANY($15::text[])
          AND fact.domain_family = 'supply_chain'
          AND fact.is_tombstone = FALSE
        OFFSET 0
    ) AS fact
),
vulnerability_os_package AS (
    SELECT
        'vulnerability.os_package' AS family,
        COUNT(*)::int AS fact_count,
        MAX(os_package.observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM os_package_active AS os_package
)
`
