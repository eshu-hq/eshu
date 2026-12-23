-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
--
-- #10822 Slice S1: claim columns for the repository retirement runner on
-- repository_retirements.
--
--   - fenced_at: stamped once inside the phase-1 fence transaction when the
--     tombstone marker commits; the runner claims only fenced rows.
--   - lease_epoch: fencing token incremented on every ClaimNext so a stale
--     lease owner's mutations are rejected after takeover.
--   - takeover_at: stamped when ClaimNext takes over an expired running lease.
--   - plan_hash: the runner's plan identity, stamped by compare-and-set so a
--     changed plan fails closed instead of resuming under a different shape.
--
-- Pure additive, metadata-only DDL: every ADD COLUMN uses a constant default
-- or NULL, so PostgreSQL 18 changes only the catalog and rewrites no heap.
-- Zero triggers, zero backfills, zero locks on hot tables beyond the brief
-- ACCESS EXCLUSIVE on repository_retirements itself (a small tombstone
-- table). A pre-552 binary never names these columns, so binary rollback is
-- safe; drop the columns only after no 552 binary runs.
ALTER TABLE repository_retirements
    ADD COLUMN IF NOT EXISTS fenced_at TIMESTAMPTZ NULL;
ALTER TABLE repository_retirements
    ADD COLUMN IF NOT EXISTS lease_epoch BIGINT NOT NULL DEFAULT 0;
ALTER TABLE repository_retirements
    ADD COLUMN IF NOT EXISTS takeover_at TIMESTAMPTZ NULL;
ALTER TABLE repository_retirements
    ADD COLUMN IF NOT EXISTS plan_hash TEXT NOT NULL DEFAULT '';
