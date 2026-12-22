// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// ListReadinessQuery is the full supply-chain readiness query: the family CTEs
// in ListReadinessQueryCore, followed by the unsupported-target and
// source-snapshot CTEs, followed by the final SELECT that assembles one row
// per evidence family for the requested target.
//
// A var, not a const: the derived-state leg splices the fleet probe CTEs
// built by readinessDerivedReleaseFleetProbeCTE (#10135).
var ListReadinessQuery = ListReadinessQueryCore +
	listSupplyChainImpactReadinessQueryUnsupportedAndSource +
	listSupplyChainImpactReadinessQueryScanTier +
	listSupplyChainImpactReadinessQuerySelect

// ListReadinessQueryCore is the first half of ListReadinessQuery: one CTE per
// evidence family (vulnerability advisory/exploitability, package
// consumption/registry, SBOM component/attestation, container image identity,
// vulnerability source snapshot) scoped to the caller's target — CVE ID,
// package ID, repository ID, image digest, or image ref, in any combination.
var ListReadinessQueryCore = listSupplyChainImpactReadinessQueryCoreBeforePackageManifest +
	listSupplyChainImpactReadinessPackageManifestQuery +
	listSupplyChainImpactReadinessQueryCoreAfterPackageManifest

// listSupplyChainImpactReadinessQueryCoreBeforePackageManifest splices the
// repository-anchored package_manifest_active CTE between the advisory/SBOM
// CTEs and package_registry_active onward.
var listSupplyChainImpactReadinessQueryCoreBeforePackageManifest = listSupplyChainImpactReadinessQueryCoreHead +
	readinessPackageManifestActiveCTE +
	listSupplyChainImpactReadinessQueryCoreFromPackageRegistry

const readinessSBOMDocumentActiveCTE = `sbom_document_active AS (
    SELECT fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'sbom.document'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
`

const readinessSBOMWarningActiveCTE = `sbom_warning_active AS (
    SELECT fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'sbom.warning'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
`

const readinessScannerWorkerWarningActiveCTE = `scanner_worker_warning_active AS (
    SELECT fact.scope_id, fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'scanner_worker.warning'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND fact.domain_family = 'supply_chain'
      AND scope.collector_kind = 'scanner_worker'
),
`

const readinessExploitabilityActiveFullCTE = `exploitability_active AS (
` + readinessExploitabilityActiveCTE

const readinessPackageConsumptionCorrelationActiveCTE = `package_consumption_correlation_active AS (
    SELECT fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = ANY($3::text[])
      AND fact.domain_family = 'reducer_derived'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
`

const listSupplyChainImpactReadinessQueryCoreHead = "\nWITH " +
	readinessSBOMDocumentActiveCTE +
	readinessSBOMWarningActiveCTE +
	readinessScannerWorkerWarningActiveCTE +
	readinessExploitabilityActiveFullCTE +
	readinessPackageConsumptionCorrelationActiveCTE

const readinessPackageRegistryActiveCTE = `package_registry_active AS (
    SELECT fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = ANY($4::text[])
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND scope.collector_kind = 'package_registry'
),
`

const readinessPackageRegistryWarningActiveCTE = `package_registry_warning_active AS (
    SELECT fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'package_registry.warning'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
      AND scope.collector_kind = 'package_registry'
),
`

const readinessContainerImageIdentityActiveCTE = `container_image_identity_active AS (
    SELECT
        support.digest,
        MAX(support.observed_at) AS observed_at,
        BOOL_OR($14 <> '' AND support.image_ref = $14) AS matches_image_ref
    FROM container_image_identity_current_supports AS support
    WHERE 'reducer_container_image_identity' = ANY($7::text[])
      AND (
          ($12 <> '' AND support.digest = $12)
          OR ($14 <> '' AND support.image_ref = $14)
      )
    GROUP BY support.digest
),
`

const readinessVulnerabilitySourceSnapshotActiveCTE = `vulnerability_source_snapshot_active AS NOT MATERIALIZED (
    SELECT fact.scope_id, fact.payload, fact.observed_at
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE fact.fact_kind = ANY($8::text[])
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
),
`

const readinessTargetImageDigestsCTE = `target_image_digests AS (
    SELECT DISTINCT NULLIF(TRIM($12), '') AS digest
    WHERE $12 <> ''
    UNION
    SELECT DISTINCT NULLIF(TRIM(identity.digest), '') AS digest
    FROM container_image_identity_active AS identity
    WHERE $14 <> ''
      AND identity.matches_image_ref
      AND NULLIF(TRIM(identity.digest), '') IS NOT NULL
),
`

const readinessSBOMAttestationActiveCTE = `sbom_attestation_active AS (
    -- #13146: drive fact-first from target_image_digests behind OFFSET 0 with
    -- the literal fact_kind so generic plans use
    -- fact_records_sbom_attestation_attachments_subject_idx.
    SELECT matched.observed_at
    FROM target_image_digests AS target
    CROSS JOIN LATERAL (
        SELECT fact.observed_at
        FROM (
            SELECT fact.scope_id, fact.generation_id, fact.observed_at
            FROM fact_records AS fact
            WHERE fact.fact_kind = 'reducer_sbom_attestation_attachment'
              AND fact.fact_kind = ANY($6::text[])
              AND fact.domain_family = 'reducer_derived'
              AND fact.is_tombstone = FALSE
              AND fact.payload->>'subject_digest' = target.digest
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
),
`

const readinessTargetConsumptionKeysCTE = `target_consumption_keys AS (
    SELECT DISTINCT ecosystem, package_name
    FROM UNNEST($17::text[], $18::text[]) AS key(ecosystem, package_name)
),
`

const readinessTargetConsumptionPackageIDsCTE = `target_consumption_package_ids AS (
    SELECT DISTINCT NULLIF(TRIM(package_id), '') AS package_id
    FROM UNNEST($19::text[]) AS package_id
    WHERE NULLIF(TRIM(package_id), '') IS NOT NULL
),
`

const readinessTargetVulnerabilitySourceEcosystemsCTE = `target_vulnerability_source_ecosystems AS (
    SELECT DISTINCT NULLIF(LOWER(TRIM(payload->'entity_metadata'->>'package_manager') COLLATE "C") COLLATE "default", '') AS ecosystem
    FROM package_manifest_active
    WHERE $11 <> ''
      AND payload->>'repo_id' = $11
    UNION
    SELECT DISTINCT NULLIF(LOWER(TRIM(consumption.payload->>'ecosystem') COLLATE "C") COLLATE "default", '') AS ecosystem
    FROM package_consumption_correlation_active AS consumption
    WHERE ($10 <> '' OR $11 <> '')
      AND (
          ($11 <> '' AND consumption.payload->>'repository_id' = $11)
          OR ($10 <> '' AND consumption.payload->>'package_id' = $10)
      )
    UNION
    SELECT DISTINCT NULLIF(LOWER(TRIM(registry.payload->>'package_manager') COLLATE "C") COLLATE "default", '') AS ecosystem
    FROM package_registry_active AS registry
    WHERE $10 <> ''
      AND registry.payload->>'package_id' = $10
    UNION
    SELECT DISTINCT ecosystem
    FROM target_consumption_keys
    UNION
    SELECT DISTINCT NULLIF(LOWER(TRIM(
        CASE
            WHEN $10 LIKE 'pkg:%' THEN SPLIT_PART(SUBSTRING($10 FROM 5), '/', 1)
            WHEN POSITION('://' IN $10) > 0 THEN SPLIT_PART($10, '://', 1)
            ELSE ''
        END
    ) COLLATE "C") COLLATE "default", '') AS ecosystem
    WHERE $10 <> ''
),
`

const readinessTargetAdvisoryPackagesCTE = `target_advisory_packages AS MATERIALIZED (
    SELECT DISTINCT NULLIF(TRIM($10), '') AS package_id
    WHERE $10 <> ''
    UNION
    SELECT package_id
    FROM target_consumption_package_ids
    UNION
    SELECT DISTINCT NULLIF(TRIM(consumption.payload->>'package_id'), '') AS package_id
    FROM package_consumption_correlation_active AS consumption
    WHERE $11 <> ''
      AND consumption.payload->>'repository_id' = $11
      AND NULLIF(TRIM(consumption.payload->>'package_id'), '') IS NOT NULL
),
`

const readinessVulnerabilityAdvisoryFullCTE = `vulnerability_advisory AS (
` + readinessVulnerabilityAdvisoryCTE

const readinessVulnerabilityExploitabilityCTE = `vulnerability_exploitability AS (
    SELECT
        'vulnerability.exploitability' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM exploitability_active
    WHERE $13 = ''
      AND ($9 = '' OR payload->>'cve_id' = $9)
),
`

const readinessPackageConsumptionCorrelationCTE = `package_consumption_correlation AS (
    SELECT
        'package.consumption' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM package_consumption_correlation_active
    WHERE (NOT $20 OR $9 <> '' OR $10 <> '' OR $11 <> '')
      AND ($11 = '' OR payload->>'repository_id' = $11)
      AND (
          NOT $20
          OR payload->>'package_id' IN (SELECT package_id FROM target_consumption_package_ids)
      )
),
`

var listSupplyChainImpactReadinessQueryCoreFromPackageRegistry = readinessPackageRegistryActiveCTE +
	readinessPackageRegistryWarningActiveCTE +
	readinessContainerImageIdentityActiveCTE +
	readinessVulnerabilitySourceSnapshotActiveCTE +
	readinessTargetImageDigestsCTE +
	readinessSBOMAttestationActiveCTE +
	readinessTargetConsumptionKeysCTE +
	readinessTargetConsumptionPackageIDsCTE +
	readinessTargetVulnerabilitySourceEcosystemsCTE +
	readinessConfiguredSourceTargetsCTE + "\n" +
	readinessTargetAdvisoryPackagesCTE +
	readinessVulnerabilityAdvisoryFullCTE +
	readinessVulnerabilityExploitabilityCTE +
	readinessPackageConsumptionCorrelationCTE

const listSupplyChainImpactReadinessQueryCoreAfterPackageManifest = listSupplyChainImpactReadinessQueryCoreAfterPackageManifestPrefix +
	listSupplyChainImpactReadinessSBOMComponentQuery +
	listSupplyChainImpactReadinessQueryCoreAfterPackageManifestSuffix

const listSupplyChainImpactReadinessQueryCoreAfterPackageManifestPrefix = `
package_registry_scope_packages AS (
    SELECT DISTINCT NULLIF(TRIM($10), '') AS package_id
    WHERE $10 <> ''
    UNION
    SELECT package_id
    FROM target_consumption_package_ids
    WHERE ($9 <> '' OR $10 <> '' OR $11 <> '')
    UNION
    SELECT DISTINCT NULLIF(TRIM(consumption.payload->>'package_id'), '') AS package_id
    FROM package_consumption_correlation_active AS consumption
    WHERE $11 <> ''
      AND consumption.payload->>'repository_id' = $11
      AND NULLIF(TRIM(consumption.payload->>'package_id'), '') IS NOT NULL
),
package_registry_scoped AS (
    SELECT
        package_registry_scope_packages.package_id,
        COUNT(package_registry_active.payload)::int AS fact_count,
        MAX(package_registry_active.observed_at) AS latest_observed_at
    FROM package_registry_scope_packages
    LEFT JOIN package_registry_active
      ON package_registry_active.payload->>'package_id' = package_registry_scope_packages.package_id
    GROUP BY package_registry_scope_packages.package_id
),
package_registry AS (
    SELECT
        'package.registry' AS family,
        COALESCE(SUM(fact_count), 0)::int AS fact_count,
        CASE
            WHEN COUNT(*) = 0 THEN NULL::timestamptz
            WHEN BOOL_OR(fact_count = 0) THEN NULL::timestamptz
            ELSE MIN(latest_observed_at)
        END AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM package_registry_scoped
),
`

const readinessSBOMAttestationAndImageIdentityCTEs = `sbom_attestation AS (
    SELECT
        'sbom.attestation' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM sbom_attestation_active
),
container_image_identity AS (
    SELECT
        'container_image.identity' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM container_image_identity_active
    WHERE digest IN (SELECT digest FROM target_image_digests)
       OR ($14 <> '' AND matches_image_ref)
),
`

const readinessVulnerabilitySourceSnapshotCTE = `vulnerability_source_snapshot AS (
    SELECT
        'vulnerability.source_snapshot' AS family,
        COUNT(*)::int AS fact_count,
        MAX(observed_at) AS latest_observed_at,
        BOOL_OR(payload @> '{"complete": false}'::jsonb) AS target_incomplete,
        ARRAY_REMOVE(
            ARRAY_AGG(DISTINCT NULLIF(TRIM(payload->>'warning_message'), ''))
                FILTER (WHERE payload @> '{"complete": false}'::jsonb),
            NULL
        ) AS incomplete_reasons,
        COALESCE(
            JSONB_AGG(DISTINCT JSONB_STRIP_NULLS(JSONB_BUILD_OBJECT(
                'source', payload->>'source', 'ecosystem', payload->>'ecosystem',
                'cache_artifact_version', payload->>'cache_artifact_version',
                'snapshot_digest', payload->>'cache_snapshot_digest',
                'last_updated_at', CASE WHEN payload->>'source' = 'nvd'
                    THEN COALESCE(NULLIF(payload->>'cache_updated_at', ''), TO_CHAR(snapshot.observed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'))
                    ELSE payload->>'cache_updated_at' END,
                'freshness', CASE WHEN payload->>'source' = 'nvd'
                    THEN COALESCE(NULLIF(payload->>'cache_freshness', ''), 'fresh')
                    ELSE payload->>'cache_freshness' END,
                'complete', payload @> '{"complete": true}'::jsonb,
                'warning_code', payload->>'warning_code', 'warning_message', payload->>'warning_message'
            ))) FILTER (WHERE payload IS NOT NULL),
            '[]'::jsonb
        )::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM (
        SELECT scope_id FROM target_vulnerability_source_scopes
        UNION
        SELECT scope_id FROM nvd_rolling_window_scopes
        UNION
        SELECT scope_id FROM ghsa_rolling_window_scopes
    ) AS candidate
    -- #12445: probe only the candidate scopes' snapshot facts. OFFSET 0 keeps
    -- one keyed fact_records_scope_generation_idx probe per distinct scope
    -- instead of a scan of every active scope; UNION dedups the scopes so a
    -- fact is counted once, as the EXISTS semi-join below requires.
    CROSS JOIN LATERAL (
        SELECT snapshot.scope_id, snapshot.payload, snapshot.observed_at
        FROM vulnerability_source_snapshot_active AS snapshot
        WHERE snapshot.scope_id = candidate.scope_id
        OFFSET 0
    ) AS snapshot
    WHERE EXISTS (
        SELECT 1
        FROM target_vulnerability_source_scopes AS target
        WHERE target.scope_id = snapshot.scope_id
          AND target.collector_instance_id = snapshot.payload->>'collector_instance_id'
          AND target.source = snapshot.payload->>'source'
    )
       OR EXISTS (
        SELECT 1
        FROM nvd_rolling_window_scopes AS rolling
        WHERE rolling.scope_id = snapshot.scope_id
          AND rolling.collector_instance_id = snapshot.payload->>'collector_instance_id'
          AND rolling.source = snapshot.payload->>'source'
    )
       OR EXISTS (
        SELECT 1
        FROM ghsa_rolling_window_scopes AS rolling
        WHERE rolling.scope_id = snapshot.scope_id
          AND rolling.collector_instance_id = snapshot.payload->>'collector_instance_id'
          AND rolling.source = snapshot.payload->>'source'
    )
),
`

const listSupplyChainImpactReadinessQueryCoreAfterPackageManifestSuffix = readinessSBOMAttestationAndImageIdentityCTEs +
	readinessVulnerabilitySourceSnapshotCTE
