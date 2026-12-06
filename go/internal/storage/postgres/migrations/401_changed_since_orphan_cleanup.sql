-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: one-shot cleanup of any pre-existing changed_since_* ledger orphans
-- left behind before migration 400 installed ingestion_scopes_changed_since_cleanup.
-- Kept in its own file apart from CREATE TRIGGER per the #7961 lock-shape gate.
--
-- Aligns with migration 400 and LinkWriter/DeleteOrphanScope cursor-first lock
-- discipline so concurrent writers or orphan sweeps never deadlock (40P01) or
-- hit lock_timeout (55P03) on a held cursor:
--   1. Lock cursor-present orphan scopes FIRST in deterministic COLLATE "C"
--      order with FOR UPDATE OF cursor SKIP LOCKED.
--   2. Discover cursor-absent orphan scopes across the remaining five
--      changed_since_* tables via per-table loose index scans, excluding any
--      scope that exists in ingestion_scopes or has a row in
--      changed_since_scope_cursor (so a held cursor skipped by SKIP LOCKED is
--      never touched in any child or state table).
--   3. Delete only the admitted scopes in table order across all six
--      changed_since_* tables with WHERE scope_id = ANY(cleanable_scopes).

DO $cleanup$
DECLARE
    cleanable_scopes text[];
BEGIN
    WITH RECURSIVE
    locked_cursors AS MATERIALIZED (
        SELECT cursor.scope_id
        FROM changed_since_scope_cursor AS cursor
        WHERE NOT EXISTS (
            SELECT 1
            FROM ingestion_scopes AS s
            WHERE s.scope_id = cursor.scope_id
        )
        ORDER BY cursor.scope_id COLLATE "C"
        FOR UPDATE OF cursor SKIP LOCKED
    ),
    delta_scopes AS (
        (SELECT scope_id FROM changed_since_link_deltas ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_link_deltas AS t
            WHERE t.scope_id > delta_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM delta_scopes
        WHERE delta_scopes.scope_id IS NOT NULL
    ),
    bucket_scopes AS (
        (SELECT scope_id FROM changed_since_link_bucket_counts ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_link_bucket_counts AS t
            WHERE t.scope_id > bucket_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM bucket_scopes
        WHERE bucket_scopes.scope_id IS NOT NULL
    ),
    link_scopes AS (
        (SELECT scope_id FROM changed_since_links ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_links AS t
            WHERE t.scope_id > link_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM link_scopes
        WHERE link_scopes.scope_id IS NOT NULL
    ),
    key_state_scopes AS (
        (SELECT scope_id FROM changed_since_key_state ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_key_state AS t
            WHERE t.scope_id > key_state_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM key_state_scopes
        WHERE key_state_scopes.scope_id IS NOT NULL
    ),
    activation_scopes AS (
        (SELECT scope_id FROM changed_since_activations ORDER BY scope_id LIMIT 1)
        UNION ALL
        SELECT (
            SELECT t.scope_id
            FROM changed_since_activations AS t
            WHERE t.scope_id > activation_scopes.scope_id
            ORDER BY t.scope_id
            LIMIT 1
        )
        FROM activation_scopes
        WHERE activation_scopes.scope_id IS NOT NULL
    ),
    cursor_absent_candidates AS (
        SELECT scope_id FROM delta_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM bucket_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM link_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM key_state_scopes WHERE scope_id IS NOT NULL
        UNION
        SELECT scope_id FROM activation_scopes WHERE scope_id IS NOT NULL
    ),
    cursor_absent_orphans AS (
        SELECT candidate.scope_id
        FROM cursor_absent_candidates AS candidate
        WHERE NOT EXISTS (
            SELECT 1
            FROM ingestion_scopes AS s
            WHERE s.scope_id = candidate.scope_id
        )
          AND NOT EXISTS (
            SELECT 1
            FROM changed_since_scope_cursor AS cursor
            WHERE cursor.scope_id = candidate.scope_id
        )
    ),
    admitted AS (
        SELECT scope_id FROM locked_cursors
        UNION
        SELECT scope_id FROM cursor_absent_orphans
    )
    SELECT array_agg(scope_id ORDER BY scope_id COLLATE "C")
    INTO cleanable_scopes
    FROM admitted;

    IF cleanable_scopes IS NULL OR array_length(cleanable_scopes, 1) IS NULL THEN
        RETURN;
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
END;
$cleanup$;
