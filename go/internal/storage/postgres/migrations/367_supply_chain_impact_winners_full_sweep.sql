-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11119: the persisted cursor of the bounded full winners resweep.
--
-- The full resweep used to run in one READ COMMITTED transaction that held
-- the resweep advisory lock and one snapshot from the drain to the commit.
-- On the QA corpus that is 6,388 to 6,635 seconds, so a pod roll discards
-- all of it and the snapshot pins the vacuum horizon and blocks
-- CREATE INDEX CONCURRENTLY. The full now runs as a start transaction, many
-- short batch transactions and one final transaction. This singleton row
-- holds the sweep in progress between them:
--
--   - full_id numbers the sweep; it grows by one at each start.
--   - s_start is the stamp ceiling S read from the DB clock at the start.
--     NULL means no sweep is running.
--   - target_contract_version is the binary contract the sweep writes. A
--     newer binary restarts a sweep whose target is lower; a binary that
--     reads this table stands down on a higher target. Binaries older than
--     this migration never read the table (see the last paragraph).
--   - supports_ready pins the probe key space for the whole sweep, so a
--     gate flip mid-sweep restarts it instead of mixing two key spaces.
--   - the five cursor columns hold the last identifier of the last
--     committed batch (all NULL before the first batch), in the
--     supports_keyed_triple_guard_idx key order.
--   - ranges_done is set by the batch that read the open last range. The
--     cursor is NULL both before the first batch and after the last one, so
--     only this column tells "start over" from "only the final stamp is
--     left": a pod that dies between the last batch and the final
--     transaction leaves ranges_done set, and the next pod runs only the
--     final transaction.
--
--   - reason is the start reason (contract_version, no_watermark,
--     supports_ready or keyed_cap), for the start log and the operator.
--   - drained_by_source sums, by capture source, the dirty_version of the
--     marks the committed batches drained, so the final result reports
--     every consumed mark and the NVD trip tally rides each drain.
--   - last_full_s_start is the S_start of the last finished sweep. The
--     supports-ready gate owes a full only when the supports marker
--     completed after GREATEST(watermark, last_full_s_start): a sweep that
--     started after the marker covered the whole table even when its final
--     stamp is capped under an older queued mark.
--
-- supply_chain_impact_winners_full_sweep_scope_marks records, at the start,
-- the (seq, dirty_version) of every kind='scope' dirty-log row the start
-- sees, keyed by full_id. The final transaction deletes the rows that still
-- match (a re-marked row carries a higher version and stays queued), before
-- the stamp reads the residual minimum. Nothing is deleted before the final,
-- so an abort or a restart loses no scope mark. A start clears the rows of
-- every other full_id.
--
-- A batch advances the cursor in the same transaction as its drains and its
-- winner writes, by compare-and-set on full_id and the five cursor columns:
-- two pods cannot commit one batch twice, and a lost race rolls the batch
-- back. Only the final transaction stamps the watermark and the contract.
-- The row is created on first read by the reducer
-- (INSERT ... ON CONFLICT DO NOTHING), so this file stays DDL only (#7961).
--
-- Additive and idempotent. Older binaries never read the table; a rollback
-- leaves it unused, and their single-transaction full takes the same
-- advisory lock, so a newer binary's batch retries on lock_busy.
CREATE TABLE IF NOT EXISTS supply_chain_impact_winners_full_sweep (
    singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1),
    full_id BIGINT NOT NULL DEFAULT 0,
    target_contract_version BIGINT,
    s_start TIMESTAMPTZ,
    prev_watermark TIMESTAMPTZ,
    supports_ready BOOLEAN,
    cursor_package_id TEXT,
    cursor_repository_id TEXT,
    cursor_subject_digest TEXT,
    cursor_c0 TEXT,
    cursor_advisory_id TEXT,
    ranges_done BOOLEAN NOT NULL DEFAULT FALSE,
    batches_done BIGINT NOT NULL DEFAULT 0,
    copies_scanned BIGINT NOT NULL DEFAULT 0,
    identifiers BIGINT NOT NULL DEFAULT 0,
    marks_drained BIGINT NOT NULL DEFAULT 0,
    inserted BIGINT NOT NULL DEFAULT 0,
    updated BIGINT NOT NULL DEFAULT 0,
    deleted BIGINT NOT NULL DEFAULT 0,
    unchanged BIGINT NOT NULL DEFAULT 0,
    started_at TIMESTAMPTZ,
    last_full_completed_at TIMESTAMPTZ,
    last_full_seconds DOUBLE PRECISION,
    last_full_batches BIGINT,
    reason TEXT,
    drained_by_source JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_full_s_start TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT supply_chain_impact_winners_full_sweep_cursor_shape CHECK (
        (cursor_package_id IS NULL AND cursor_repository_id IS NULL
            AND cursor_subject_digest IS NULL AND cursor_c0 IS NULL AND cursor_advisory_id IS NULL)
        OR
        (cursor_package_id IS NOT NULL AND cursor_repository_id IS NOT NULL
            AND cursor_subject_digest IS NOT NULL AND cursor_c0 IS NOT NULL AND cursor_advisory_id IS NOT NULL)
    ),
    CONSTRAINT supply_chain_impact_winners_full_sweep_running_shape CHECK (
        s_start IS NOT NULL
        OR (cursor_package_id IS NULL AND target_contract_version IS NULL AND supports_ready IS NULL
            AND NOT ranges_done)
    ),
    CONSTRAINT supply_chain_impact_winners_full_sweep_done_shape CHECK (
        NOT ranges_done OR cursor_package_id IS NULL
    )
);

CREATE TABLE IF NOT EXISTS supply_chain_impact_winners_full_sweep_scope_marks (
    full_id BIGINT NOT NULL,
    seq BIGINT NOT NULL,
    dirty_version BIGINT NOT NULL,
    PRIMARY KEY (full_id, seq)
);
