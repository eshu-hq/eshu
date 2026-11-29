-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11728: durable owed set for the periodic deferred-maintenance reopen.
-- A row records that the (scope_id, generation_id) partition of one reopen
-- domain (deployment_mapping or code_import_repo_edge) owes a reducer replay
-- the bounded reopen wave did not admit this pass. The reopen gate treats an
-- owed partition as wanted even when its partition memo hits, so a deferred
-- replay is never dropped (the next pass's memo skip-set cannot erase it).
--
-- owed_since is the first pass that deferred the partition; the wave drains
-- owed partitions oldest first and ON CONFLICT DO NOTHING keeps the oldest
-- stamp. Rows cascade with their scope and generation, like migration 042's
-- partition memo, so retention needs no extra delete step.
--
-- A new, empty table: no DML here and no rewrite of an existing table. The
-- two foreign keys take SHARE ROW EXCLUSIVE on ingestion_scopes and
-- scope_generations only for the catalog update. An older binary never reads
-- or writes the table.
CREATE TABLE IF NOT EXISTS deferred_maintenance_reopen_owed (
    domain TEXT NOT NULL,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    owed_since TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (domain, scope_id, generation_id)
);
-- Serves the generation cascade and the retention row-count arm, which both
-- probe by generation_id (the primary key leads with domain).
CREATE INDEX IF NOT EXISTS deferred_maintenance_reopen_owed_generation_idx
    ON deferred_maintenance_reopen_owed (generation_id, scope_id);
