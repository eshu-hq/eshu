// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"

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

const listSupplyChainImpactReadinessQueryUnsupportedAndSource = `
package_dependency_gap_active AS (
    -- #7007/#7088: bounded to the requested repository's own scopes.
    -- These provenance-only kinds are rare (17 active rows on QA; the
    -- ~810 active scopes counted in the #7007 measurement, 819 in #7088's,
    -- 799 of them repository scopes); unbounded, the read probed fact_records once per
    -- active scope (8.0s of an 8.1s readiness read), and bounded by scope
    -- alone it still scanned the whole active scope (up to 241,726
    -- content_entity rows). The only consumer, unsupported_target_rows
    -- below, already requires "$11 <> '' AND payload->>'repo_id' = $11", so
    -- requiring both here is a pure narrowing. source_key is the repository
    -- id the git collector stamps on every repository and repository_ref
    -- scope (buildScope in collector/repo/git,
    -- TestBuildScopeRepositorySourceKeyMatchesMetadataRepoID), so it reaches
    -- every scope the repo_id payload predicate would. That is a
    -- PRECONDITION, also relied on by package_manifest_active: a scope whose
    -- source_key differs from its facts' repo_id (a scope written without
    -- collector metadata) drops out. Starting from those
    -- scopes, the LATERAL probe (OFFSET 0 keeps it unflattened) reads
    -- migration 159's repo-leading partial index with the repository, scope
    -- and active generation in its Index Cond; the IN list must stay
    -- textually identical to that index predicate so Postgres proves the
    -- implication. A consumer that needs these rows without a repository
    -- anchor must not reuse this CTE unchanged.
    SELECT fact.payload, fact.observed_at
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    CROSS JOIN LATERAL (
        SELECT dependency.payload, dependency.observed_at
        FROM fact_records AS dependency
        WHERE dependency.scope_id = scope.scope_id
          AND dependency.generation_id = scope.active_generation_id
          AND dependency.fact_kind = 'content_entity' AND dependency.domain_family = 'code'
          AND dependency.source_system = 'git'
          AND dependency.is_tombstone = FALSE
          AND dependency.payload->>'entity_type' = 'Variable'
          AND dependency.payload->>'repo_id' = $11
          AND dependency.payload->'entity_metadata'->>'config_kind' IN (
              'vcs_dependency',
              'path_dependency',
              'url_dependency',
              'editable_dependency',
              'unsupported_dependency'
          ) AND ` + storagepostgres.NotCentralVersionDeclarationSQL + ` -- #9073: central pins declare no dependency, so they are not gaps; same predicate as the package.consumption arm.
        OFFSET 0
    ) AS fact
    WHERE $11 <> ''
      AND scope.source_key = $11
      AND generation.status = 'active'
),
unsupported_target_rows AS (
    -- Owned dependency rows in an ecosystem the supply-chain matcher cannot
    -- resolve (no precise version/range match available today). Reported as
    -- target_kind=ecosystem so callers see real observed coverage gaps.
    -- Bounded to an explicit repository_id anchor so a cve_id-only or
    -- subject_digest-only scope cannot trigger an unbounded global scan of
    -- every dependency row in the fact store.
    SELECT
        'ecosystem' AS target_kind,
        'unsupported_ecosystem' AS reason,
        NULLIF(LOWER(TRIM(payload->'entity_metadata'->>'package_manager') COLLATE "C") COLLATE "default", '') AS ecosystem,
        NULL::text AS lockfile_flavor,
        NULL::text AS feature_token
    FROM package_manifest_active
    WHERE $11 <> ''
      AND payload->>'repo_id' = $11
      AND NULLIF(LOWER(TRIM(payload->'entity_metadata'->>'package_manager') COLLATE "C") COLLATE "default", '') IS NOT NULL
      AND LOWER(TRIM(payload->'entity_metadata'->>'package_manager') COLLATE "C") COLLATE "default" NOT IN
          ('npm', 'nuget', 'maven', 'cargo', 'pypi', 'swift', 'composer', 'go', 'rubygems', 'hex')
    UNION ALL
    -- Package-manager files Eshu parsed but where the lockfile recorded an
    -- unsupported feature (e.g., Yarn Berry patch directives). The row was
    -- admitted so the dependency identity is preserved, but the lockfile
    -- chain cannot prove exact-version impact for this entry. Bounded to
    -- an explicit repository_id anchor for the same reason.
    SELECT
        'package_manager_file' AS target_kind,
        'lockfile_unsupported_feature' AS reason,
        NULL::text AS ecosystem,
        NULLIF(TRIM(payload->'entity_metadata'->>'package_manager_flavor'), '') AS lockfile_flavor,
        NULLIF(TRIM(payload->'entity_metadata'->>'lockfile_unsupported_feature'), '') AS feature_token
    FROM package_manifest_active
    WHERE $11 <> ''
      AND payload->>'repo_id' = $11
      AND NULLIF(TRIM(payload->'entity_metadata'->>'lockfile_unsupported_feature'), '') IS NOT NULL
    UNION ALL
    -- VCS, path, URL, editable, and other provenance-only dependency rows
    -- identify real owned dependency inputs but do not prove a registry
    -- package version. Keep them as unsupported target evidence instead of
    -- admitting them as clean or silently dropping them from readiness.
    SELECT
        'dependency_source' AS target_kind,
        CASE payload->'entity_metadata'->>'config_kind'
            WHEN 'vcs_dependency' THEN 'vcs_dependency_unsupported'
            WHEN 'path_dependency' THEN 'path_dependency_unsupported'
            WHEN 'url_dependency' THEN 'url_dependency_unsupported'
            WHEN 'editable_dependency' THEN 'editable_dependency_unsupported'
            ELSE 'unsupported_dependency_unsupported'
        END AS reason,
        NULLIF(LOWER(TRIM(payload->'entity_metadata'->>'package_manager') COLLATE "C") COLLATE "default", '') AS ecosystem,
        NULLIF(TRIM(payload->'entity_metadata'->>'package_manager_flavor'), '') AS lockfile_flavor,
        NULLIF(TRIM(payload->'entity_metadata'->>'config_kind'), '') AS feature_token
    FROM package_dependency_gap_active
    WHERE $11 <> ''
      AND payload->>'repo_id' = $11
    UNION ALL
    -- SBOM targets where the document parser recorded an unsupported field
    -- or a malformed document. Joined to sbom.document so the requested digest
    -- or image_ref-derived digest scope filter applies; sbom.warning payloads
    -- only carry document_id. Bounded to an explicit image anchor so a
    -- repository_id-only scope cannot collect SBOM warnings from unrelated
    -- images.
    SELECT
        'sbom_target' AS target_kind,
        NULLIF(TRIM(warn.payload->>'reason'), '') AS reason,
        NULL::text AS ecosystem,
        NULL::text AS lockfile_flavor,
        NULL::text AS feature_token
    FROM sbom_warning_active AS warn
    JOIN sbom_document_active AS doc
      ON doc.payload->>'document_id' = warn.payload->>'document_id'
    WHERE doc.payload->>'subject_digest' IN (SELECT digest FROM target_image_digests)
      AND warn.payload->>'reason' IN ('unsupported_field', 'malformed_document')
    UNION ALL
    -- Package-registry metadata documents Eshu observed but skipped because
    -- the source body exceeded the configured byte limit. Bounded to a
    -- package_id anchor, or to a repository_id with an already-materialized
    -- package consumption correlation for the same package_id, so cve-only
    -- and subject-only scopes cannot scan warning facts globally.
    SELECT
        'package_registry_metadata' AS target_kind,
        NULLIF(TRIM(warn.payload->>'warning_code'), '') AS reason,
        NULLIF(LOWER(TRIM(warn.payload->>'ecosystem') COLLATE "C") COLLATE "default", '') AS ecosystem,
        NULL::text AS lockfile_flavor,
        NULL::text AS feature_token
    FROM package_registry_warning_active AS warn
    WHERE ($10 <> '' OR $11 <> '') AND warn.payload->>'warning_code' IN (
        'unsupported_metadata_source',
        'registry_not_found',
        'metadata_too_large',
        'malformed_metadata',
        'credentials_missing'
      )
      AND (
          ($10 <> '' AND warn.payload->>'package_id' = $10)
          OR (
              $11 <> ''
              AND EXISTS (
                  SELECT 1
                  FROM package_consumption_correlation_active AS consumption
                  WHERE consumption.payload->>'repository_id' = $11
                    AND consumption.payload->>'package_id' = warn.payload->>'package_id'
              )
          )
      )
    UNION ALL
    -- Scanner-worker image targets where an analyzer was not configured or
    -- cannot support the image shape. Bounded to an explicit digest, image_ref,
    -- or scope id so repository-scoped reads do not report image analyzer gaps
    -- globally.
    SELECT
        'image_target' AS target_kind,
        NULLIF(TRIM(warn.payload->>'reason'), '') AS reason,
        NULL::text AS ecosystem,
        NULL::text AS lockfile_flavor,
        NULL::text AS feature_token
    FROM scanner_worker_warning_active AS warn
    WHERE ($12 <> '' OR $14 <> '')
      AND warn.payload->>'target_kind' = 'image'
      AND warn.payload->>'reason' IN ('analyzer_not_configured', 'image_analyzer_unsupported_target')
      AND (
          (
              $12 <> ''
              AND (
                  warn.payload->>'image_digest' = $12
                  OR warn.scope_id = $12
                  OR RIGHT(warn.scope_id, LENGTH('@' || $12)) = '@' || $12
              )
          )
          OR (
              $14 <> ''
              AND (
                  warn.payload->>'image_ref' = $14
                  OR warn.scope_id = $14
                  OR RIGHT(warn.scope_id, LENGTH('@' || $14)) = '@' || $14
              )
          )
      )
),
unsupported_target AS (
    SELECT
        'vulnerability.unsupported_target' AS family,
        COUNT(*)::int AS fact_count,
        NULL::timestamptz AS latest_observed_at,
        NULL::boolean AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        COALESCE(
            (
                SELECT JSONB_AGG(entry ORDER BY entry->>'target_kind', entry->>'reason', entry->>'ecosystem', entry->>'lockfile_flavor', entry->>'feature_token')
                FROM (
                    SELECT JSONB_STRIP_NULLS(JSONB_BUILD_OBJECT(
                        'target_kind', target_kind,
                        'reason', reason,
                        'ecosystem', ecosystem,
                        'lockfile_flavor', lockfile_flavor,
                        'feature_token', feature_token,
                        'count', COUNT(*)::int
                    )) AS entry
                    FROM unsupported_target_rows
                    GROUP BY target_kind, reason, ecosystem, lockfile_flavor, feature_token
                ) AS grouped_targets
            ),
            '[]'::jsonb
        )::text AS unsupported_targets_json
    FROM unsupported_target_rows
),
configured_vulnerability_source_state_candidates AS (
    SELECT
        target.collector_instance_id,
        target.scope_id,
        target.source,
        COALESCE(state.ecosystem, target.ecosystem, '') AS ecosystem,
        state.window_start,
        state.window_end,
        state.last_attempt_at,
        state.last_success_at,
        state.next_retry_at,
        state.last_error_class,
        COALESCE(state.freshness_state, 'pending') AS freshness_state,
        COALESCE(state.terminal_status, 'pending') AS terminal_status,
        COALESCE(state.result_count, 0) AS result_count,
        COALESCE(state.warning_count, 0) AS warning_count,
        state.updated_at,
        target.coverage_eligible AND committed.covered AS coverage_eligible,
        target.coverage_eligible AND committed.zero_result AS coverage_zero,
        target.coverage_eligible AND NOT committed.covered AS coverage_missing,
        -- A target that lists several CVEs certifies none of them absent once
        -- NVD returned any record for that target (#9322): absence stays per
        -- target, and the response row says so.
        target.source = 'nvd' AND COALESCE(JSONB_ARRAY_LENGTH(target.expected_descriptor->'cve_ids'), 0) > 1 AS multi_cve_target
    FROM (
        SELECT * FROM target_vulnerability_source_scopes
        ORDER BY collector_instance_id, scope_id, source, ecosystem
        LIMIT 200
    ) AS target
    -- Keep the 200-target limit ahead of keyed state reads. OFFSET 0 prevents
    -- Postgres from flattening this lateral lookup into a full state scan.
    LEFT JOIN LATERAL (
        SELECT * FROM vulnerability_source_states AS state
        WHERE state.collector_instance_id = target.collector_instance_id
          AND state.scope_id = target.scope_id
          AND state.source = target.source
        OFFSET 0
    ) AS state ON TRUE
    -- A source-state success is written before the generation commit. Only
    -- an active, complete snapshot for this exact executed selector proves the
    -- target ran (covered). Absence is certified only when that snapshot also
    -- counted zero records (zero_result); a covered snapshot that counted a
    -- record is not a coverage gap. Legacy snapshots without a descriptor fail
    -- this match. result_count must be a non-negative JSON integer; the regex
    -- rejects a fractional value without a cast that could raise.
    CROSS JOIN LATERAL (
        SELECT COUNT(*) > 0 AS covered,
            COALESCE(BOOL_AND(snapshot.payload->'result_count' = '0'::jsonb), FALSE) AS zero_result
        FROM (
            SELECT snapshot.payload FROM vulnerability_source_snapshot_active AS snapshot
            WHERE target.coverage_eligible
              AND snapshot.scope_id = target.scope_id
              AND snapshot.payload->>'collector_instance_id' = target.collector_instance_id
              AND snapshot.payload->>'source' = 'nvd'
              AND snapshot.payload @> '{"complete": true}'::jsonb
              AND NULLIF(TRIM(snapshot.payload->>'warning_code'), '') IS NULL
              AND NULLIF(TRIM(snapshot.payload->>'warning_message'), '') IS NULL
              AND JSONB_TYPEOF(snapshot.payload->'result_count') = 'number'
              AND snapshot.payload->>'result_count' ~ '^[0-9]+$'
              AND COALESCE(NULLIF(snapshot.payload->>'cache_freshness', ''), 'fresh') = 'fresh'
              AND CASE WHEN JSONB_TYPEOF(snapshot.payload->'coverage_descriptor') = 'object'
                  THEN (snapshot.payload->'coverage_descriptor') - 'executed_endpoint'::text = target.expected_descriptor
                   AND (target.expected_descriptor->'endpoint_candidates') ?
                       (snapshot.payload->'coverage_descriptor'->>'executed_endpoint')
                  ELSE FALSE END
            OFFSET 0
        ) AS snapshot
    ) AS committed
),
-- govulncheck scanner state (#10029): one aggregate source-state row per
-- scope whose unfinished go_reachability scanner_worker.warning facts name
-- a repository the request anchors ($11). The govulncheck scan path writes
-- no vulnerability_source_states row of its own, so without this candidate
-- readiness never reports the govulncheck source even while the warnings (and
-- the findings' missing evidence) prove a run went partial. A scope a
-- stored govulncheck row already covers keeps that row: the NOT EXISTS arm
-- below skips it, so this candidate only ADDS a row scanner results did not
-- write. Finished scans (analysis completed) report nothing unscanned and
-- contribute no row; an image analyzer's warnings speak for that analyzer,
-- not for govulncheck. Freshness is partial, never failed: the warnings prove
-- at least one module went unscanned, and the per-module fatality stays on
-- the warning facts and the findings' missing evidence, not on this
-- repository aggregate.
govulncheck_scanner_state_candidates AS (
    SELECT
        NULLIF(TRIM(MAX(warn.payload->>'collector_instance_id')), '') AS collector_instance_id,
        warn.scope_id AS scope_id,
        'govulncheck' AS source,
        'gomod' AS ecosystem,
        NULL::timestamptz AS window_start,
        NULL::timestamptz AS window_end,
        MAX(warn.observed_at) AS last_attempt_at,
        NULL::timestamptz AS last_success_at,
        NULL::timestamptz AS next_retry_at,
        MIN(TRIM(warn.payload->>'reason')) AS last_error_class,
        'partial' AS freshness_state,
        'pending' AS terminal_status,
        0 AS result_count,
        COUNT(*)::int AS warning_count,
        MAX(warn.observed_at) AS updated_at,
        FALSE AS coverage_eligible,
        FALSE AS coverage_zero,
        FALSE AS coverage_missing,
        FALSE AS multi_cve_target
    FROM scanner_worker_warning_active AS warn
    WHERE $11 <> ''
      AND warn.payload->>'analyzer' = 'go_reachability'
      AND warn.payload->>'repository_id' = $11
      AND COALESCE(TRIM(warn.payload->>'analysis_status'), '') <> 'completed'
      AND NULLIF(TRIM(warn.payload->>'reason'), '') IS NOT NULL
      -- A module-scoped warning (non-blank relative_path, #11002) counts
      -- only when a go_module_evidence row in the same scope names that
      -- go.mod: the reducer joins the warning to findings through those
      -- rows, so a warning for a go.mod with no evidence joins nothing and
      -- must not flip the scope partial. Blank stays repository scope. The
      -- (scope_id, generation_id, fact_kind) probe below is served by
      -- fact_records_scope_generation_idx; warnings stay rare and
      -- repository-bounded, so no new index.
      AND (
          COALESCE(TRIM(warn.payload->>'relative_path'), '') = ''
          OR EXISTS (
              SELECT 1
              FROM fact_records AS evidence
              JOIN ingestion_scopes AS evidence_scope
                ON evidence_scope.scope_id = evidence.scope_id
               AND evidence_scope.active_generation_id = evidence.generation_id
              JOIN scope_generations AS evidence_generation
                ON evidence_generation.scope_id = evidence.scope_id
               AND evidence_generation.generation_id = evidence.generation_id
              WHERE evidence.scope_id = warn.scope_id
                AND evidence.fact_kind = 'vulnerability.go_module_evidence' AND evidence.domain_family = 'supply_chain'
                AND evidence.is_tombstone = FALSE
                AND evidence_generation.status = 'active'
                AND evidence.payload->>'repository_id' = $11
                AND evidence.payload->>'relative_path' = warn.payload->>'relative_path'
          )
      )
      AND NOT EXISTS (
          SELECT 1
          FROM vulnerability_source_states AS state
          WHERE state.source = 'govulncheck'
            AND state.scope_id = warn.scope_id
      )
    GROUP BY warn.scope_id
),
vulnerability_source_state_candidates AS (
    SELECT *, NULL::jsonb AS derived_detail FROM configured_vulnerability_source_state_candidates
    UNION ALL
    SELECT * FROM derived_vulnerability_source_state_candidates
    UNION ALL
    SELECT * FROM nvd_rolling_window_state_candidates
    UNION ALL
    SELECT * FROM ghsa_rolling_window_state_candidates
    UNION ALL
    SELECT *, NULL::jsonb AS derived_detail FROM govulncheck_scanner_state_candidates
),
vulnerability_source_state AS (
    SELECT
        'vulnerability.source_state' AS family,
        0::int AS fact_count,
        MAX(updated_at) AS latest_observed_at,
        BOOL_OR(coverage_missing OR freshness_state IN ('pending', 'stale', 'rate_limited', 'failed', 'partial')) AS target_incomplete,
        -- A skipped aggregate is never incomplete: nothing is in flight for
        -- it. Its planner reasons still surface here as osv:skipped:<reason>
        -- so the envelope can name the terminal verdict without package names.
        COALESCE(ARRAY_REMOVE(ARRAY_AGG(DISTINCT CASE
            WHEN coverage_missing THEN source || ':committed_snapshot_missing'
            WHEN freshness_state IN ('pending', 'stale', 'rate_limited', 'failed', 'partial')
                THEN source || ':' || freshness_state
            ELSE NULL END), NULL), '{}'::text[])
        -- Name each uncovered release, so an operator can see which release of
        -- a multi-release package holds coverage back: osv:failed:alpine:v3.17.
        || COALESCE((
            SELECT ARRAY_AGG(DISTINCT kept.source || ':' || kept.aged_freshness || ':' || kept.distro || ':' || kept.release)
            FROM derived_vulnerability_source_kept AS kept
            WHERE kept.release IS NOT NULL AND kept.distro IS NOT NULL
              AND kept.aged_freshness IN ('pending', 'stale', 'rate_limited', 'failed', 'partial')
        ), '{}'::text[])
        || COALESCE((
            SELECT ARRAY_AGG(DISTINCT 'osv:skipped:' || skip.skip_reason)
            FROM vulnerability_source_state_candidates AS skipped_candidates
            CROSS JOIN LATERAL JSONB_ARRAY_ELEMENTS_TEXT(
                COALESCE(skipped_candidates.derived_detail->'skip_reasons', '[]'::jsonb)
            ) AS skip(skip_reason)
            WHERE skipped_candidates.derived_detail IS NOT NULL
              AND NULLIF(TRIM(skip.skip_reason), '') IS NOT NULL
              AND skipped_candidates.freshness_state = 'skipped'
        ), '{}'::text[]) AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        COALESCE(
            JSONB_AGG(DISTINCT JSONB_STRIP_NULLS(JSONB_BUILD_OBJECT(
                'collector_instance_id', collector_instance_id,
                'scope_id', scope_id,
                'source', source,
                'ecosystem', ecosystem,
                'collection_window', JSONB_STRIP_NULLS(JSONB_BUILD_OBJECT(
                    'start', TO_CHAR(window_start AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                    'end', TO_CHAR(window_end AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
                )),
                'last_attempt_at', TO_CHAR(last_attempt_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                'last_success_at', TO_CHAR(last_success_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                'next_retry_at', TO_CHAR(next_retry_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                'last_error_class', last_error_class,
                'freshness_state', freshness_state,
                'terminal_status', terminal_status,
                'result_count', result_count,
                'warning_count', warning_count,
                'coverage_eligible', coverage_eligible,
                'coverage_zero', coverage_zero,
                'multi_cve_target', multi_cve_target,
                'updated_at', TO_CHAR(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
            )) || COALESCE(derived_detail, '{}'::jsonb)) FILTER (WHERE scope_id IS NOT NULL),
            '[]'::jsonb
        )::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM vulnerability_source_state_candidates
),
vulnerability_source_state_invalid AS (
    SELECT 'vulnerability.source_state_invalid' AS family,
        0::int AS fact_count,
        NULL::timestamptz AS latest_observed_at,
        invalid AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM invalid_vulnerability_source_targets
),
vulnerability_source_state_overflow AS (
    SELECT 'vulnerability.source_state_overflow' AS family,
        0::int AS fact_count,
        NULL::timestamptz AS latest_observed_at,
        overflow AS target_incomplete,
        NULL::text[] AS incomplete_reasons,
        NULL::text AS source_snapshots_json,
        NULL::text AS source_states_json,
        NULL::text AS unsupported_targets_json
    FROM target_vulnerability_source_overflow
),
`
