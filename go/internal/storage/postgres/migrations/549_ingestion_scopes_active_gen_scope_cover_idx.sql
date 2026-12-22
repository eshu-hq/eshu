-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
--
-- #11941: covering partial B-tree index on ingestion_scopes for the
-- reducer claim stale gate's active-scope anti-join subquery
-- (reducerClaimStaleGateCTEs), which selects (active_generation_id,
-- scope_id) WHERE active_generation_id IS NOT NULL once per claim. The
-- existing unique index on (active_generation_id) cannot cover scope_id,
-- so the planner sequentially scanned the wide ingestion_scopes heap
-- (JSONB payload included). INCLUDE (scope_id) makes that read an
-- Index Only Scan with zero heap fetches after VACUUM. Uniqueness stays
-- owned by ingestion_scopes_active_generation_idx; this index is a
-- non-unique covering read path and creates no second ON CONFLICT
-- arbiter.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on ingestion_scopes, never
-- blocking concurrent activations, supersessions, or scope reads.
CREATE INDEX CONCURRENTLY IF NOT EXISTS ingestion_scopes_active_gen_scope_cover_idx
    ON ingestion_scopes (active_generation_id) INCLUDE (scope_id)
    WHERE active_generation_id IS NOT NULL;
