-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
-- NO_TRANSACTION

-- #11943 Stage 2B-1: partial btree backing CVE-only signal invalidation
-- (EPSS/KEV/retraction/operator suppressions) against owned asset scopes in
-- supply_chain_impact_canonical_winners without scanning fact_records. Single
-- statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_winners_cve_owner_idx
    ON supply_chain_impact_canonical_winners (cve_id, owner_scope_id)
    WHERE cve_id <> '' AND owner_scope_id <> '';
