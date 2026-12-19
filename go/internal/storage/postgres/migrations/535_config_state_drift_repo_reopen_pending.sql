-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12248 Wave 2A: durable pending markers for failed KindRepository
-- config_state_drift reopen triggers.
--
-- Before this migration, a failed TriggerConfigStateDriftForRepository call
-- inside runConfigStateDriftTriggerHook wrote nothing at all (its tx rolled
-- back, fingerprint row included): an already-succeeded or in-flight
-- config_state_drift row an idle repository's reopen failed to flag stayed
-- stale until that repository's next commit or a state serial bump on an
-- owned backend, because the catch-up sweep and bootstrap re-enqueue skip
-- rows that already exist (ON CONFLICT DO NOTHING).
--
-- One row per repository scope (keyed by scope_id with ON DELETE CASCADE
-- from ingestion_scopes): the generation_id whose reopen failed, a bounded
-- exponential-backoff retry clock (attempt_count, next_retry_at), and the
-- last failure text (last_error). The hook records the marker when the
-- trigger fails; ConfigStateDriftCatchUpSweeper claims due rows with
-- FOR UPDATE SKIP LOCKED and retries them through the same trigger, so an
-- idle repository's failed reopen converges within one sweep interval. A
-- newer generation's record replaces an older one, and clears are fenced on
-- (scope_id, generation_id) so an older generation's retry success never
-- clears a newer generation's pending row. Rows are never dropped silently:
-- every outcome is either retried with backoff or cleared by a fence its
-- test pins.
CREATE TABLE IF NOT EXISTS config_state_drift_repo_reopen_pending (
    scope_id TEXT PRIMARY KEY
        REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS config_state_drift_repo_reopen_pending_due_idx
    ON config_state_drift_repo_reopen_pending (next_retry_at, scope_id);
