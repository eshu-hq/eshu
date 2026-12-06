-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12160: partial btree backing the digest-bounded KubernetesNamespace
-- environment lookup (SelectKubernetesNamespaceEnvironmentsByDigestQuery) so
-- runtime-context hydration probes only the page's matched (cluster_id,
-- namespace) pairs in latest-first order instead of scanning and ranking every
-- active kubernetes_live.namespace fact across the fleet. Keep this the sole
-- statement in the file so CONCURRENTLY runs outside a transaction block.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_kubernetes_live_namespace_lookup_idx
    ON fact_records (
        BTRIM(payload->>'cluster_id'),
        BTRIM(payload->>'namespace'),
        observed_at DESC,
        fact_id DESC
    )
    WHERE fact_kind = 'kubernetes_live.namespace'
      AND is_tombstone = FALSE;
