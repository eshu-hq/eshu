-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: partial btree backing the empty-owner fallback arm
-- (owner_scope_id = '' AND winner_scope_id = ANY($scopeGrant)) on
-- supply_chain_impact_canonical_winners so PostgreSQL can plan a BitmapOr
-- index scan across repository_id, owner_scope_id, and legacy winner_scope_id
-- with zero sequential scans. Tiny once winners carry owner_scope_id.
-- Single statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_canonical_winners_legacy_scope_idx
    ON supply_chain_impact_canonical_winners (winner_scope_id, priority_score DESC, finding_id)
    WHERE owner_scope_id = '';
