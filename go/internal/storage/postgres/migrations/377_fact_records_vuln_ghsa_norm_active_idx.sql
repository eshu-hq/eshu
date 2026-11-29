-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11492: narrow partial expression index serving incremental
-- advisory_catalog_rollup GHSA 1-hop norm expansion
-- (ExpandNormsFromActiveFactsSQL) and targeted GHSA newest-copy election
-- (RecomputeKeysQuery's ghsa_newest_copy CTE and winner_has_package probe).
-- Scoped strictly to active GHSA vulnerability.cve and
-- vulnerability.affected_package rows so incremental dirty-scope drains probe
-- O(touched GHSA norms) instead of scanning all active vulnerability facts.
-- Single statement: a concurrent build cannot run inside a transaction
-- block. The matching bootstrap definition lives in
-- schema_fact_records_vulnerability_indexes.go.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_vuln_ghsa_norm_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), ''),
            NULLIF(BTRIM(payload->>'cve_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND is_tombstone = FALSE
      AND LOWER(BTRIM(payload->>'source')) = 'ghsa';
