// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// readinessExploitabilityActiveCTE is the exploitability_active body (#12445):
// three disjoint fact-first arms behind OFFSET 0 fences, each gated on an
// empty $13 because vulnerability_exploitability counts nothing when an
// advisory_id is requested. The literal kinds are exactly vulnerabilityExploitabilityFactKinds
// (pinned by TestReadinessExploitabilityActiveIsFactFirst); $2 stays bound.
//   - Arm 1 ($9 cve_id set): fact_records_vulnerability_active_cve_lookup_v2_idx
//   - Arm 2 ($9 empty, KEV): fact_records_vulnerability_known_exploited_active_scan_idx
//   - Arm 3 ($9 empty, EPSS): fact_records_vulnerability_epss_active_scan_idx (migration 477)
//
// The unanchored arms scan the kind-partial index across every retained
// generation and keep the active ones. In the QA environment the old shape
// looped all 8,660 active scopes through fact_records_scope_generation_idx
// (about 100k buffers) to find 3,992 active rows. Re-proof trigger: retained EPSS or KEV
// history growing past ~10x its active rows.
const readinessExploitabilityActiveCTE = `    SELECT fact.payload, fact.observed_at
    FROM (
        SELECT fact.scope_id, fact.generation_id, fact.payload, fact.observed_at
        FROM fact_records AS fact
        WHERE $13 = '' AND $9 <> ''
          AND fact.fact_kind = ANY(ARRAY[
              'vulnerability.epss_score',
              'vulnerability.known_exploited'
          ]::text[])
          AND fact.fact_kind = ANY($2::text[])
          AND fact.domain_family = 'supply_chain'
          AND fact.is_tombstone = FALSE
          AND fact.payload->>'cve_id' = $9
        OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
    UNION ALL
    SELECT fact.payload, fact.observed_at
    FROM (
        SELECT fact.scope_id, fact.generation_id, fact.payload, fact.observed_at
        FROM fact_records AS fact
        WHERE $13 = '' AND $9 = ''
          AND fact.fact_kind = 'vulnerability.known_exploited'
          AND fact.fact_kind = ANY($2::text[])
          AND fact.domain_family = 'supply_chain'
          AND fact.is_tombstone = FALSE
        OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
    UNION ALL
    SELECT fact.payload, fact.observed_at
    FROM (
        SELECT fact.scope_id, fact.generation_id, fact.payload, fact.observed_at
        FROM fact_records AS fact
        WHERE $13 = '' AND $9 = ''
          AND fact.fact_kind = 'vulnerability.epss_score'
          AND fact.fact_kind = ANY($2::text[])
          AND fact.domain_family = 'supply_chain'
          AND fact.is_tombstone = FALSE
        OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
),
`

// readinessVulnerabilityAdvisoryCTE splits advisory readiness into four
// disjoint UNION ALL arms so anchored calls probe the partial vulnerability
// indexes fact-first behind OFFSET 0 fences instead of scanning every active
// scope's fact_records (#12192):
//   - Arm 1 (cve_id): fact_records_vulnerability_active_cve_lookup_v2_idx
//   - Arm 2 (package_id, 5 kinds): fact_records_vulnerability_active_package_lookup_v2_idx
//   - Arm 3 (package_id, affected_package): fact_records_vulnerability_affected_package_lookup_idx
//   - Arm 4 (unanchored fallback): gated by $9..$14 all empty (never executed on anchored reads).
const readinessVulnerabilityAdvisoryCTE = `    SELECT
        'vulnerability.advisory' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM (
        SELECT fact.observed_at
        FROM (
            SELECT fact.scope_id, fact.generation_id, fact.observed_at
            FROM fact_records AS fact
            WHERE $9 <> ''
              AND fact.fact_kind = ANY(ARRAY[
                  'vulnerability.cve',
                  'vulnerability.affected_package',
                  'vulnerability.affected_product',
                  'vulnerability.epss_score',
                  'vulnerability.known_exploited',
                  'vulnerability.reference'
              ]::text[])
              AND fact.fact_kind = ANY($1::text[])
              AND fact.domain_family = 'supply_chain'
              AND fact.is_tombstone = FALSE
              AND fact.payload->>'cve_id' = $9
              AND (
                  $13 = ''
                  OR fact.payload->>'advisory_id' = $13
                  OR fact.payload->>'ghsa_id' = $13
                  OR fact.payload->>'osv_id' = $13
              )
            OFFSET 0
        ) AS fact
        JOIN ingestion_scopes AS scope
          ON scope.scope_id = fact.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE generation.status = 'active'
        UNION ALL
        SELECT matched.observed_at
        FROM target_advisory_packages AS pkg
        CROSS JOIN LATERAL (
            SELECT fact.observed_at
            FROM (
                SELECT fact.scope_id, fact.generation_id, fact.observed_at
                FROM fact_records AS fact
                WHERE ($10 <> '' OR $11 <> '' OR $14 <> '' OR EXISTS (SELECT 1 FROM target_image_digests))
                  AND fact.fact_kind = ANY(ARRAY[
                      'vulnerability.cve',
                      'vulnerability.affected_product',
                      'vulnerability.epss_score',
                      'vulnerability.known_exploited',
                      'vulnerability.reference'
                  ]::text[])
                  AND fact.fact_kind = ANY($1::text[])
                  AND fact.domain_family = 'supply_chain'
                  AND fact.is_tombstone = FALSE
                  AND fact.payload->>'package_id' = pkg.package_id
                  AND NOT ($9 <> '' AND COALESCE(fact.payload->>'cve_id', '') = $9)
                  AND (
                      $13 = ''
                      OR fact.payload->>'advisory_id' = $13
                      OR fact.payload->>'ghsa_id' = $13
                      OR fact.payload->>'osv_id' = $13
                  )
                OFFSET 0
            ) AS fact
            JOIN ingestion_scopes AS scope
              ON scope.scope_id = fact.scope_id
             AND scope.active_generation_id = fact.generation_id
            JOIN scope_generations AS generation
              ON generation.scope_id = fact.scope_id
             AND generation.generation_id = fact.generation_id
            WHERE generation.status = 'active'
        ) AS matched
        UNION ALL
        SELECT matched.observed_at
        FROM target_advisory_packages AS pkg
        CROSS JOIN LATERAL (
            SELECT fact.observed_at
            FROM (
                SELECT fact.scope_id, fact.generation_id, fact.observed_at
                FROM fact_records AS fact
                WHERE ($10 <> '' OR $11 <> '' OR $14 <> '' OR EXISTS (SELECT 1 FROM target_image_digests))
                  AND fact.fact_kind = 'vulnerability.affected_package'
                  AND fact.fact_kind = ANY($1::text[])
                  AND fact.domain_family = 'supply_chain'
                  AND fact.is_tombstone = FALSE
                  AND fact.payload->>'package_id' = pkg.package_id
                  AND NOT ($9 <> '' AND COALESCE(fact.payload->>'cve_id', '') = $9)
                  AND (
                      $13 = ''
                      OR fact.payload->>'advisory_id' = $13
                      OR fact.payload->>'ghsa_id' = $13
                      OR fact.payload->>'osv_id' = $13
                  )
                OFFSET 0
            ) AS fact
            JOIN ingestion_scopes AS scope
              ON scope.scope_id = fact.scope_id
             AND scope.active_generation_id = fact.generation_id
            JOIN scope_generations AS generation
              ON generation.scope_id = fact.scope_id
             AND generation.generation_id = fact.generation_id
            WHERE generation.status = 'active'
        ) AS matched
        UNION ALL
        SELECT fact.observed_at
        FROM fact_records AS fact
        JOIN ingestion_scopes AS scope
          ON scope.scope_id = fact.scope_id
         AND scope.active_generation_id = fact.generation_id
        JOIN scope_generations AS generation
          ON generation.scope_id = fact.scope_id
         AND generation.generation_id = fact.generation_id
        WHERE $9 = '' AND $10 = '' AND $11 = '' AND $12 = '' AND $14 = ''
          AND fact.fact_kind = ANY($1::text[])
          AND fact.domain_family = 'supply_chain'
          AND fact.is_tombstone = FALSE
          AND generation.status = 'active'
          AND (
              $13 = ''
              OR fact.payload->>'advisory_id' = $13
              OR fact.payload->>'ghsa_id' = $13
              OR fact.payload->>'osv_id' = $13
          )
    ) AS advisory
),
`

// The component's document_id is scoped by the active SBOM document's scope and generation.
const listSupplyChainImpactReadinessSBOMComponentQuery = `
sbom_component AS (
    SELECT 'sbom.component' AS family, COUNT(DISTINCT component.fact_id)::int AS fact_count,
        MAX(component.observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete, NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json, NULL::text AS source_states_json, NULL::text AS unsupported_targets_json
    FROM (
        SELECT document.scope_id, document.generation_id, document.payload->>'document_id' AS document_id
        FROM fact_records AS document
        JOIN ingestion_scopes AS document_scope
          ON document_scope.scope_id = document.scope_id AND document_scope.active_generation_id = document.generation_id
        JOIN scope_generations AS document_generation
          ON document_generation.scope_id = document.scope_id AND document_generation.generation_id = document.generation_id
        WHERE document.fact_kind = 'sbom.document' AND document.domain_family = 'supply_chain'
          AND document.is_tombstone = FALSE AND document_generation.status = 'active'
          AND document.payload->>'subject_digest' IN (SELECT digest FROM target_image_digests)
        OFFSET 0
    ) AS document
    JOIN fact_records AS component
      ON component.scope_id = document.scope_id
     AND component.generation_id = document.generation_id
     AND component.payload->>'document_id' = document.document_id
    WHERE component.fact_kind = 'sbom.component' AND component.fact_kind = ANY($5::text[]) AND component.domain_family = 'supply_chain'
      AND component.is_tombstone = FALSE
),
`

const listSupplyChainImpactReadinessQuerySelect = `
SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_advisory
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_exploitability
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM package_consumption_correlation
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM package_manifest_dependency
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM package_registry
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM sbom_component
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM sbom_attestation
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM container_image_identity
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_source_snapshot
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_source_state
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_source_state_invalid
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_source_state_overflow
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM unsupported_target
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM scanner_worker_analysis
UNION ALL SELECT family, fact_count, latest_observed_at, target_incomplete, incomplete_reasons, source_snapshots_json, source_states_json, unsupported_targets_json FROM vulnerability_os_package
`
