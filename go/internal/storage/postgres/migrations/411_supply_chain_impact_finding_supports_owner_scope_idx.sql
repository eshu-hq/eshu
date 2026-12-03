-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: partial btree backing indexable owner_scope_id grants on
-- supply_chain_impact_finding_supports (paired with active-generation lookup).
-- Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_owner_scope_idx
    ON supply_chain_impact_finding_supports (owner_scope_id, generation_id)
    WHERE owner_scope_id <> '';
