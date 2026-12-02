-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11938: record the primary WAL LSN when a generation activates so LSN-fenced
-- standby readers can fence bounded heavy supply-chain reads against recently
-- activated generations. NULL means the row predates this column or has not yet
-- activated.
--
-- Nullable and without a default, so ADD COLUMN is a catalog-only change with
-- no table rewrite; its ACCESS EXCLUSIVE lock is held only for that catalog
-- update and bounded by the runner's lock_timeout and retry (schema.go), as in
-- migrations 148 and 149. No index (read by primary key or active scope join),
-- no backfill, and no CHECK. Keep this the only statement in the file.
ALTER TABLE scope_generations
    ADD COLUMN IF NOT EXISTS committed_lsn pg_lsn;
