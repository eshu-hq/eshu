-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: atomically clean up changed_since_* ledger rows when scopes are
-- deleted from ingestion_scopes without adding foreign keys (preserving the
-- #7115 / Gate G13 zero-KEY-SHARE invariant on ingestion_scopes during link
-- inserts and updates).
--
-- Replacing the runner's per-cycle orphanScopesQuery anti-join poll with this
-- AFTER DELETE FOR EACH STATEMENT trigger eliminates steady-state orphan
-- polling while preserving the #7127 non-blocking writer fence:
--   1. Lock changed_since_scope_cursor FIRST in deterministic COLLATE "C"
--      order with FOR UPDATE OF cursor SKIP LOCKED (matching LinkWriter's
--      cursor-first lock order so the trigger can never deadlock with or
--      block behind an in-flight LinkNext holding a cursor row for up to 150s).
--   2. Admit only deleted scopes whose cursor was acquired via SKIP LOCKED OR
--      which had no cursor row at all; any scope actively locked by an
--      in-flight LinkWriter is skipped immediately without waiting and reaped
--      later by the runner's low-frequency orphan safety sweep.
--
-- Pre-existing orphans are cleaned up in the companion migration 401 so this
-- file carries no bulk DML alongside CREATE TRIGGER (#7961 lock-shape gate).
-- The pg_trigger guard keeps re-applies lock-free. Runs SECURITY DEFINER with
-- a pinned search_path (matching migrations 272 and 375) so least-privilege
-- roles deleting from ingestion_scopes (e.g. repository retirements) clean up
-- changed_since_* ledgers without requiring direct grants on those tables.

SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE OR REPLACE FUNCTION changed_since_cleanup_deleted_scopes()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
DECLARE
    cleanable_scopes text[];
BEGIN
    IF NOT EXISTS (SELECT 1 FROM old_scopes) THEN
        RETURN NULL;
    END IF;

    WITH deleted_scopes AS (
        SELECT DISTINCT scope_id
        FROM old_scopes
    ),
    locked_cursors AS (
        SELECT cursor.scope_id
        FROM changed_since_scope_cursor AS cursor
        JOIN deleted_scopes AS deleted
          ON deleted.scope_id = cursor.scope_id
        ORDER BY cursor.scope_id COLLATE "C"
        FOR UPDATE OF cursor SKIP LOCKED
    ),
    admitted AS (
        SELECT scope_id FROM locked_cursors
        UNION
        SELECT deleted.scope_id
        FROM deleted_scopes AS deleted
        WHERE NOT EXISTS (
            SELECT 1
            FROM changed_since_scope_cursor AS cursor
            WHERE cursor.scope_id = deleted.scope_id
        )
    )
    SELECT array_agg(scope_id ORDER BY scope_id COLLATE "C")
    INTO cleanable_scopes
    FROM admitted;

    IF cleanable_scopes IS NULL OR array_length(cleanable_scopes, 1) IS NULL THEN
        RETURN NULL;
    END IF;

    DELETE FROM changed_since_link_deltas
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_link_bucket_counts
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_links
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_key_state
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_activations
    WHERE scope_id = ANY(cleanable_scopes);

    DELETE FROM changed_since_scope_cursor
    WHERE scope_id = ANY(cleanable_scopes);

    RETURN NULL;
END;
$function$;

DO $trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'ingestion_scopes'::regclass
          AND tgname = 'ingestion_scopes_changed_since_cleanup'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER ingestion_scopes_changed_since_cleanup
        AFTER DELETE ON ingestion_scopes
        REFERENCING OLD TABLE AS old_scopes
        FOR EACH STATEMENT
        EXECUTE FUNCTION changed_since_cleanup_deleted_scopes();
    END IF;
END;
$trigger$;

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION changed_since_cleanup_deleted_scopes() SET search_path FROM CURRENT;
REVOKE ALL ON FUNCTION changed_since_cleanup_deleted_scopes() FROM PUBLIC;
SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
