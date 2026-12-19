-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Operator-driven standalone collector scope retirement tombstones (#12770).
--
-- One row per retired standalone non-repository collector scope. Mirrors
-- 207_repository_retirements.sql and 208_repository_retirement_graph_capture.sql
-- without repo_id:
--   - API marks and fences the scope (state = 'pending', phase = 'fenced'),
--     capturing generation ids onto the tombstone;
--   - the reducer-owned lease runner retracts Neo4j graph state
--     (phase = 'graph_retract'), purges Postgres rows (phase = 'purged'), and
--     marks the tombstone complete (state = 'complete', phase = 'complete').
--
-- No foreign key to ingestion_scopes: the tombstone outlives the purged scope.
CREATE TABLE IF NOT EXISTS scope_retirements (
    retirement_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    scope_id_hash TEXT NOT NULL,
    collector_kind TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('pending','complete')),
    phase TEXT NOT NULL CHECK (phase IN ('fenced','graph_retract','purged','complete')),
    reason_code TEXT NOT NULL CHECK (reason_code IN ('operator_retired')),
    reason_hash TEXT NOT NULL,
    actor_class TEXT NOT NULL,
    actor_id_hash TEXT NOT NULL,
    idempotency_key_hash TEXT NOT NULL,
    generation_ids_hash TEXT NOT NULL DEFAULT '',
    captured_generation_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    rows_deleted JSONB NOT NULL DEFAULT '{}'::jsonb,
    graph_nodes_deleted BIGINT NOT NULL DEFAULT 0,
    graph_relationships_deleted BIGINT NOT NULL DEFAULT 0,
    graph_step_cursor TEXT NOT NULL DEFAULT '',
    lease_owner TEXT NULL,
    claim_until TIMESTAMPTZ NULL,
    next_attempt_at TIMESTAMPTZ NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    last_error_class TEXT NOT NULL DEFAULT '',
    requested_at TIMESTAMPTZ NOT NULL,
    retired_at TIMESTAMPTZ NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

-- Exactly one open retirement row per scope_id.
CREATE UNIQUE INDEX IF NOT EXISTS scope_retirements_open_scope_idx
    ON scope_retirements (scope_id) WHERE state <> 'complete';

-- Idempotency: a repeated operator request with the same key resumes the
-- existing open row instead of opening a second retirement.
CREATE UNIQUE INDEX IF NOT EXISTS scope_retirements_open_idempotency_idx
    ON scope_retirements (scope_id, idempotency_key_hash) WHERE state <> 'complete';

-- Reducer runner's claim index over pending tombstones.
CREATE INDEX IF NOT EXISTS scope_retirements_pending_claim_idx
    ON scope_retirements (next_attempt_at, requested_at)
    WHERE state = 'pending';
