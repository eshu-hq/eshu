-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: partial btree backing indexable owner_scope_id grants on
-- supply_chain_impact_canonical_winners in priority/keyset order. Single
-- statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_canonical_winners_owner_scope_idx
    ON supply_chain_impact_canonical_winners (owner_scope_id, priority_score DESC, finding_id)
    WHERE owner_scope_id <> '';
