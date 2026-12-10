-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12415: idempotent backfill for repository_content_coverage_summaries.
--
-- Migration 473 (#12420) created repository_content_coverage_summaries empty
-- without backfilling pre-existing content_files / content_entities rows, so
-- read-only API replicas serving get_repo_summary on already-indexed
-- repositories miss the rollup and hit the 2 s content_store_coverage_timeout
-- fallback.
--
-- Populates one rollup row per repository present in content_files,
-- content_entities, or both (FULL OUTER JOIN), matching ContentWriter.Write
-- and ContentReader.RepositoryCoverage JSON shapes and ordering exactly.
-- ON CONFLICT (repo_id) DO NOTHING preserves any existing authoritative row
-- and makes re-execution strictly idempotent.
WITH file_langs AS (
    SELECT
        repo_id,
        coalesce(language, 'unknown') AS language,
        count(*)::bigint AS file_count,
        max(indexed_at) AS max_indexed_at
    FROM content_files
    GROUP BY repo_id, coalesce(language, 'unknown')
),
file_totals AS (
    SELECT
        repo_id,
        coalesce(sum(file_count), 0)::bigint AS file_count,
        max(max_indexed_at) AS file_indexed_at,
        coalesce(
            jsonb_agg(
                jsonb_build_object('language', language, 'file_count', file_count)
                ORDER BY file_count DESC, language ASC
            ),
            '[]'::jsonb
        ) AS languages
    FROM file_langs
    GROUP BY repo_id
),
entity_types AS (
    SELECT
        repo_id,
        entity_type,
        count(*)::bigint AS entity_count,
        max(indexed_at) AS max_indexed_at
    FROM content_entities
    GROUP BY repo_id, entity_type
),
entity_totals AS (
    SELECT
        repo_id,
        coalesce(sum(entity_count), 0)::bigint AS entity_count,
        max(max_indexed_at) AS entity_indexed_at,
        coalesce(
            jsonb_agg(
                jsonb_build_object('entity_type', entity_type, 'count', entity_count)
                ORDER BY entity_count DESC, entity_type ASC
            ),
            '[]'::jsonb
        ) AS entity_types
    FROM entity_types
    GROUP BY repo_id
)
INSERT INTO repository_content_coverage_summaries (
    repo_id,
    file_count,
    entity_count,
    file_indexed_at,
    entity_indexed_at,
    languages,
    entity_types,
    updated_at
)
SELECT
    coalesce(ft.repo_id, et.repo_id) AS repo_id,
    coalesce(ft.file_count, 0)::bigint AS file_count,
    coalesce(et.entity_count, 0)::bigint AS entity_count,
    ft.file_indexed_at,
    et.entity_indexed_at,
    coalesce(ft.languages, '[]'::jsonb) AS languages,
    coalesce(et.entity_types, '[]'::jsonb) AS entity_types,
    NOW()
FROM file_totals ft
FULL OUTER JOIN entity_totals et
  ON et.repo_id = ft.repo_id
ON CONFLICT (repo_id) DO NOTHING;
