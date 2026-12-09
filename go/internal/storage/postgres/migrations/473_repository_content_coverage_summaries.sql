-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12420: pre-computed per-repository content coverage summary rollup.
--
-- ContentReader.RepositoryCoverage serves get_repo_summary and
-- get_repository_coverage. On large repositories, aggregating tens of
-- thousands of content_files and hundreds of thousands of content_entities rows
-- live on every request exceeds the 2 s content_store_coverage_timeout budget.
--
-- This table stores one pre-computed coverage summary row per repository,
-- refreshed at the end of ContentWriter.Write (and lazily populated via
-- best-effort write-through on rollup miss when a primary writer is wired) and
-- cleaned up by repository retirement purge (step 2e).
--
-- Migration speed: creates the table without a blocking full-table GROUP BY
-- backfill inside the migration transaction.
CREATE TABLE IF NOT EXISTS repository_content_coverage_summaries (
    repo_id TEXT PRIMARY KEY,
    file_count BIGINT NOT NULL DEFAULT 0,
    entity_count BIGINT NOT NULL DEFAULT 0,
    file_indexed_at TIMESTAMPTZ,
    entity_indexed_at TIMESTAMPTZ,
    languages JSONB NOT NULL DEFAULT '[]'::jsonb,
    entity_types JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
