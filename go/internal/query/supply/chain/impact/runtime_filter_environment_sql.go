// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// supplyChainImpactRuntimeEnvironmentMatchesSQL renders the
// runtime_environment_matches CTE for runtime_filter_sql.go using
// %[3]s (environment), %[4]s (allowed repos), %[5]s (allowed scopes),
// and %[7]s (runtime-context exception predicate) format verbs so
// runtime_filter_sql.go stays under the 500-line file cap.
//
// Unrestricted callers (both grant arrays empty) keep the shipped
// environment-index arms. Restricted callers prune by authorized
// repositories/scopes before probing environment (#8989), mirroring
// the #12445 runtime-context partition: a direct repository_id seek
// on fact_records_ci_cd_run_correlations_lookup_idx, an allowed-scope
// closure probe on fact_records_supply_chain_impact_repo_scope_probe_idx,
// and a sparse exception probe on
// fact_records_runtime_context_exception_idx. The arms may overlap;
// runtime_filter_repositories collapses candidates with DISTINCT and
// re-applies the decoded-repository grant, so over-inclusion here is
// safe while under-inclusion would drop authorized rows. The whole
// block stays inside runtime_environment_matches so the literal-empty
// pruning in pruneLiteralEmptyRuntimeFilterDimensions stubs it
// cleanly for explain queries.
var supplyChainImpactRuntimeEnvironmentMatchesSQL = `runtime_environment_matches AS MATERIALIZED (
  SELECT scope_id, generation_id, payload
  FROM fact_records
  WHERE %[3]s <> ''
    AND COALESCE(cardinality(%[4]s::text[]), 0) = 0
    AND COALESCE(cardinality(%[5]s::text[]), 0) = 0
    AND fact_kind = 'reducer_ci_cd_run_correlation'
    AND domain_family = 'reducer_derived'
    AND is_tombstone = FALSE
    AND BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(payload->'environment') = 'string'
    AND payload->>'environment' = %[3]s

  UNION ALL

  SELECT scope_id, generation_id, payload
  FROM fact_records
  WHERE %[3]s <> ''
    AND COALESCE(cardinality(%[4]s::text[]), 0) = 0
    AND COALESCE(cardinality(%[5]s::text[]), 0) = 0
    AND fact_kind = 'reducer_ci_cd_run_correlation'
    AND domain_family = 'reducer_derived'
    AND is_tombstone = FALSE
    AND BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(payload->'environment') = 'string'
    AND payload->>'environment' IS DISTINCT FROM %[3]s
    AND payload->>'environment' IS DISTINCT FROM BTRIM(payload->>'environment')
    AND BTRIM(payload->>'environment') = %[3]s

  UNION ALL

  SELECT scope_id, generation_id, payload
  FROM fact_records
  WHERE %[3]s <> ''
    AND COALESCE(cardinality(%[4]s::text[]), 0) > 0
    AND fact_kind = 'reducer_ci_cd_run_correlation'
    AND domain_family = 'reducer_derived'
    AND is_tombstone = FALSE
    AND payload->>'repository_id' = ANY(%[4]s::text[])
    AND BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(payload->'environment') = 'string'
    AND BTRIM(payload->>'environment') = %[3]s

  UNION ALL

  SELECT env_match.scope_id, env_match.generation_id, env_match.payload
  FROM (
    SELECT sc.scope_id, sc.active_generation_id
    FROM (
      SELECT DISTINCT s
      FROM (
        SELECT unnest(%[5]s::text[]) AS s
        UNION ALL
        SELECT r FROM unnest(%[4]s::text[]) AS r
        UNION ALL
        SELECT BTRIM(r) FROM unnest(%[4]s::text[]) AS r
        UNION ALL
        SELECT 'git-repository-scope:' || r FROM unnest(%[4]s::text[]) AS r
        UNION ALL
        SELECT 'git-repository-scope:' || BTRIM(r) FROM unnest(%[4]s::text[]) AS r
      ) AS expanded
      WHERE s <> ''
    ) AS allowed_scope
    JOIN ingestion_scopes AS sc
      ON sc.scope_id = allowed_scope.s
     AND sc.active_generation_id IS NOT NULL
    WHERE %[3]s <> ''
      AND (COALESCE(cardinality(%[4]s::text[]), 0) > 0 OR COALESCE(cardinality(%[5]s::text[]), 0) > 0)
    OFFSET 0
  ) AS allowed_active_scope
  CROSS JOIN LATERAL (
    SELECT env_fact.scope_id, env_fact.generation_id, env_fact.payload
    FROM fact_records AS env_fact
    WHERE env_fact.scope_id = allowed_active_scope.scope_id
      AND env_fact.generation_id = allowed_active_scope.active_generation_id
      AND env_fact.fact_kind IN ('reducer_package_consumption_correlation', 'reducer_ci_cd_run_correlation')
      AND env_fact.fact_kind = 'reducer_ci_cd_run_correlation'
      AND env_fact.domain_family = 'reducer_derived'
      AND env_fact.is_tombstone = FALSE
      AND BTRIM(COALESCE(env_fact.payload->>'outcome', '')) IN ('', 'exact', 'derived')
      AND LOWER(BTRIM(COALESCE(env_fact.payload->>'provenance_only', ''))) <> 'true'
      AND jsonb_typeof(env_fact.payload->'environment') = 'string'
      AND BTRIM(env_fact.payload->>'environment') = %[3]s
    OFFSET 0
  ) AS env_match

  UNION ALL

  SELECT env_match.scope_id, env_match.generation_id, env_match.payload
  FROM fact_records AS env_match
  WHERE %[3]s <> ''
    AND COALESCE(cardinality(%[4]s::text[]), 0) > 0
    AND env_match.fact_kind IN ('reducer_workload_identity', 'reducer_service_catalog_correlation', 'reducer_platform_materialization', 'reducer_ci_cd_run_correlation')
    AND env_match.fact_kind = 'reducer_ci_cd_run_correlation'
    AND env_match.domain_family = 'reducer_derived'
    AND env_match.is_tombstone = FALSE
    AND %[7]s
    AND BTRIM(COALESCE(env_match.payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(env_match.payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(env_match.payload->'environment') = 'string'
    AND BTRIM(env_match.payload->>'environment') = %[3]s
),`
