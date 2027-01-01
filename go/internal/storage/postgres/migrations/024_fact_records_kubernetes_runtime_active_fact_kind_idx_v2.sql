-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Concurrent v2 leaf build of fact_records_active_fact_kind_idx on
-- fact_records_kubernetes_runtime without leading constant domain_family and gated by the
-- closed 8-family partial predicate (eshu-hq/eshu#13789, Refs #13745).
-- Single-statement concurrent leaf index build so
-- coordination.ConcurrentIndexBuildPlan disables lock_timeout and the build
-- takes ShareUpdateExclusiveLock instead of blocking writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_kubernetes_runtime_active_fact_kind_idx
    ON fact_records_kubernetes_runtime (fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE
      AND domain_family IN (
          'code', 'documentation', 'cloud_infra', 'identity_secrets',
          'kubernetes_runtime', 'supply_chain', 'operations', 'reducer_derived'
      );
