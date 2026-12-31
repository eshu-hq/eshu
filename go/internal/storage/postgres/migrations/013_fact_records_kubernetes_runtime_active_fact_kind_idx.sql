-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Concurrent leaf build of fact_records_active_fact_kind_idx on
-- fact_records_kubernetes_runtime (eshu-hq/eshu#13745). Single-statement concurrent
-- leaf index build for fact_records_kubernetes_runtime so
-- coordination.ConcurrentIndexBuildPlan disables lock_timeout and the
-- build takes ShareUpdateExclusiveLock instead of blocking writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_kubernetes_runtime_active_fact_kind_idx
    ON fact_records_kubernetes_runtime (domain_family, fact_kind, scope_id, generation_id, observed_at, fact_id)
    WHERE is_tombstone = FALSE;
