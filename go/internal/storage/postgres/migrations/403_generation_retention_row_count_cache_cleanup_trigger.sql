-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: atomically reap generation_retention_row_count_cache rows when
-- scope_generations rows are deleted (either directly by retention or via
-- ingestion_scopes cascade). Kept in its own file apart from table creation
-- (migration 402) so the trigger lock window stays isolated and idempotent.
--
-- Lock ordering matches EnsureRowCountCacheEpochsQuery,
-- UpsertRowCountCacheQuery, and InvalidateRowCountCacheQuery:
--   1. scope_generations (already locked by the outer DELETE),
--   2. ('__epoch') rows in ORDER BY generation_id COLLATE "C",
--   3. all cache rows for deleted generations in ORDER BY generation_id COLLATE "C",
--      table_name COLLATE "C".
-- This prevents 40P01 lock-order inversions under concurrent cache fill,
-- invalidation, and multi-generation deletion. Runs SECURITY DEFINER with a
-- pinned search_path (matching migrations 272 and 375) so least-privilege
-- roles cascading through scope_generations reap cached counts without direct
-- grants on the cache table.

SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE OR REPLACE FUNCTION generation_retention_row_count_cache_cleanup()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM old_generations) THEN
        RETURN NULL;
    END IF;

    PERFORM 1
    FROM generation_retention_row_count_cache AS cache
    WHERE cache.generation_id IN (SELECT DISTINCT generation_id FROM old_generations)
      AND cache.table_name = '__epoch'
    ORDER BY cache.generation_id COLLATE "C"
    FOR UPDATE;

    WITH ordered_rows AS (
        SELECT cache.ctid
        FROM generation_retention_row_count_cache AS cache
        WHERE cache.generation_id IN (SELECT DISTINCT generation_id FROM old_generations)
        ORDER BY cache.generation_id COLLATE "C", cache.table_name COLLATE "C"
        FOR UPDATE
    )
    DELETE FROM generation_retention_row_count_cache AS cache
    USING ordered_rows
    WHERE cache.ctid = ordered_rows.ctid;

    RETURN NULL;
END;
$function$;

DO $trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'scope_generations'::regclass
          AND tgname = 'scope_generations_retention_row_count_cache_cleanup'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER scope_generations_retention_row_count_cache_cleanup
        AFTER DELETE ON scope_generations
        REFERENCING OLD TABLE AS old_generations
        FOR EACH STATEMENT
        EXECUTE FUNCTION generation_retention_row_count_cache_cleanup();
    END IF;
END;
$trigger$;

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION generation_retention_row_count_cache_cleanup() SET search_path FROM CURRENT;
REVOKE ALL ON FUNCTION generation_retention_row_count_cache_cleanup() FROM PUBLIC;
SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
