-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: partial btree backing the empty-owner fallback arm
-- (scope_id = ANY($scopeGrant) AND owner_scope_id = '') on
-- supply_chain_impact_finding_supports so migrated rows incur zero heap
-- fetches on the fallback arm and legacy rows stay index-only until rewritten.
-- Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_legacy_scope_idx
    ON supply_chain_impact_finding_supports (scope_id, generation_id)
    WHERE owner_scope_id = '';
