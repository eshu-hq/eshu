-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12975: non-lockfile partial trigram GIN over source_cache. The unscoped
-- entity search emits this exact predicate by default, so the planner
-- proves this index applies and the probe and tail never spend their budget
-- on package-lock.json Variable rows (metadata->>'lockfile' = 'true'). The
-- full content_entities_source_trgm_idx (004) stays for
-- include_lockfiles=true and scoped searches.
--
-- This file must remain one concurrent statement, like 525. jsonb ->> is
-- IMMUTABLE on PostgreSQL 18, which a partial index requires. Until the
-- index is valid the same queries still run correctly on the full index,
-- only slower, so no readiness function gates on this index.
CREATE INDEX CONCURRENTLY IF NOT EXISTS content_entities_source_non_lockfile_trgm_idx
    ON content_entities USING gin (source_cache gin_trgm_ops)
    WHERE COALESCE(metadata->>'lockfile', 'false') <> 'true';
