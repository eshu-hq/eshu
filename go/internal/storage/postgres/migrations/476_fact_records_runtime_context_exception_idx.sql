-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12445: sparse partial index on fact_records for runtime-context facts
-- (workload identity, service catalog, platform materialization, and CI/CD
-- run correlations) whose decoded repository is not pinned to their own
-- envelope scope. The supply-chain impact runtime-context read
-- (SelectRuntimeContextQuery) reads these rows fact-first outside the
-- candidate scope closure instead of scanning every live row of each kind.
-- The predicate is rendered by supplyChainRuntimeContextExceptionPredicate in
-- go/internal/query/supply/chain/impact; a test pins these bytes to it so the
-- planner can prove the index from the query arm.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_runtime_context_exception_idx
    ON fact_records (scope_id, generation_id, fact_id)
    WHERE fact_kind IN ('reducer_workload_identity', 'reducer_service_catalog_correlation', 'reducer_platform_materialization', 'reducer_ci_cd_run_correlation')
      AND is_tombstone = FALSE
      AND COALESCE(
      CASE
        WHEN NULLIF(BTRIM(CASE WHEN jsonb_typeof(payload->'repository_id') = 'string' THEN payload->>'repository_id' END), '') IS NOT NULL
          THEN scope_id <> BTRIM(payload->>'repository_id')
          AND scope_id <> ('git-repository-scope:' || BTRIM(payload->>'repository_id'))
          AND NOT (fact_kind = 'reducer_ci_cd_run_correlation'
                   AND payload->>'repository_id' = BTRIM(payload->>'repository_id'))
        WHEN NULLIF(BTRIM(CASE WHEN jsonb_typeof(payload->'repo_id') = 'string' THEN payload->>'repo_id' END), '') IS NOT NULL
          THEN scope_id <> BTRIM(payload->>'repo_id')
          AND scope_id <> ('git-repository-scope:' || BTRIM(payload->>'repo_id'))
        ELSE COALESCE(jsonb_typeof(payload->'scope_id') = 'string'
                      AND BTRIM(payload->>'scope_id') <> ''
                      AND BTRIM(payload->>'scope_id') <> scope_id, FALSE)
          OR scope_id <> BTRIM(scope_id)
          OR (scope_id LIKE 'git-repository-scope:%'
              AND SUBSTRING(scope_id FROM 22) <> BTRIM(SUBSTRING(scope_id FROM 22)))
          OR COALESCE(payload->'related_scope_ids' IS NOT NULL
                      AND NOT (scope_id LIKE 'repository:%'
                               OR (scope_id LIKE 'git-repository-scope:%'
                                   AND BTRIM(SUBSTRING(scope_id FROM 22)) <> '')), FALSE)
      END,
      TRUE);
