-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12975: source-only partial trigram GIN over content_lower. The unscoped
-- grouped and unordered fast paths emit this exact predicate by default, so
-- the planner proves this index applies and never detoasts lockfiles
-- (package-lock.json, yarn.lock, pnpm-lock.yaml, composer.lock, Cargo.lock,
-- poetry.lock, Gemfile.lock) or generated blobs over 256 KiB during the
-- bitmap recheck. The full content_files_content_lower_trgm_idx (177) stays
-- for include_lockfiles=true and for the ordered walk.
--
-- This file must remain one concurrent statement: PostgreSQL rejects CREATE
-- INDEX CONCURRENTLY in a transaction block, and the migration coordinator
-- executes sole concurrent-index definitions in autocommit mode. Every
-- predicate expression is IMMUTABLE on PostgreSQL 18 (textlike and
-- octet_length both carry provolatile 'i'), which a partial index requires.
-- The build detoasts each row once to test octet_length(content_lower);
-- until the index is valid the same queries still run correctly on the full
-- 177 index, only slower, so no readiness function gates on this index.
-- Watch a live build with pg_stat_progress_create_index.
CREATE INDEX CONCURRENTLY IF NOT EXISTS content_files_source_content_lower_trgm_idx
    ON content_files USING gin (content_lower gin_trgm_ops)
    WHERE relative_path NOT LIKE '%package-lock.json' AND relative_path NOT LIKE '%yarn.lock' AND relative_path NOT LIKE '%pnpm-lock.yaml' AND relative_path NOT LIKE '%composer.lock' AND relative_path NOT LIKE '%Cargo.lock' AND relative_path NOT LIKE '%poetry.lock' AND relative_path NOT LIKE '%Gemfile.lock' AND octet_length(content_lower) <= 262144;
