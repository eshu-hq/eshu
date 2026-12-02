-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11937: per-generation row count cache for generation retention.
--
-- Caches exact per-generation row counts of generation-owned tables for
-- terminal (superseded or failed) generations so repeated planning windows,
-- rechecks, locked recounts, and multi-cycle deferred batches serve in < 1 ms
-- instead of re-executing the 48-arm multi-table scan.
--
-- No foreign key to scope_generations is declared (avoiding KEY SHARE lock
-- contention on scope_generations during cache writes and keeping the cascade
-- table census exact); companion migration 403 installs an AFTER DELETE
-- statement trigger on scope_generations that reaps deleted generations
-- atomically.
CREATE TABLE IF NOT EXISTS generation_retention_row_count_cache (
    generation_id TEXT NOT NULL,
    table_name    TEXT NOT NULL,
    row_count     BIGINT NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (generation_id, table_name)
);
