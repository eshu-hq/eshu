-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11492: partial expression index serving incremental advisory_catalog_rollup
-- key recomputation (RecomputeKeysQuery). The canonical advisory_key expression
-- normalizes case and whitespace across cve_id, advisory_id, and ghsa_id
-- (needed because real GHSA ids carry lowercase bodies such as GHSA-xxxx-...).
-- Raw payload->>'cve_id'/'advisory_id'/'ghsa_id' v2 lookup indexes cannot match
-- UPPER(TRIM(COALESCE(...))), so without this index RecomputeKeysQuery falls
-- back to full active-corpus scans of fact_records on every dirty batch.
-- Single statement: a concurrent build cannot run inside a transaction
-- block. The matching bootstrap definition lives in
-- schema_fact_records_vulnerability_indexes.go.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_vuln_advisory_key_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'cve_id'), ''),
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
      AND is_tombstone = FALSE;
