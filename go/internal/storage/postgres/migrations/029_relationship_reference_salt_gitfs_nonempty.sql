-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Add salt_gitfs_nonempty to relationship_reference_candidate_keys so the
-- deferred relationship-family load can admit YAML file facts whose parser
-- captured a non-empty parsed_file_data.salt_gitfs_remotes array through a
-- sidecar UNION ALL, without changing the v2 fact_records partial-index
-- predicate.
--
-- This file is metadata-only DDL. ADD COLUMN ... NOT NULL DEFAULT FALSE is
-- an O(1) catalog change on PostgreSQL 11+ and does not rewrite the table.
-- Do not combine it with an UPDATE: ALTER TABLE takes AccessExclusiveLock,
-- and a following unbatched UPDATE ... FROM fact_records would hold that
-- lock for the whole rewrite.
--
-- No backfill UPDATE is required. There is a bounded merge window when
-- eshu-collector-git rolls out eshu-parser v0.5.0 ahead of this core
-- change: sidecar rows written in that window keep DEFAULT FALSE even if
-- the fact payload already carries parsed_file_data.salt_gitfs_remotes.
-- Those rows self-heal on the next source repository generation commit,
-- when the relationship-reference key writer sets salt_gitfs_nonempty
-- from the structured payload. relationship_reference_candidate_keys_partition_idx
-- already leads with (scope_id, generation_id), so the sidecar UNION ALL
-- arm does not need a new partial index on this boolean.
--
-- Structured Salt extraction covers YAML-admitted Salt configs (*.yaml /
-- *.yml). Non-YAML master.d/*.conf and extensionless master files remain
-- raw_text in eshu-parser and never populate this flag. No new
-- fact_records payload JSONB index is added.

ALTER TABLE relationship_reference_candidate_keys
    ADD COLUMN IF NOT EXISTS salt_gitfs_nonempty BOOLEAN NOT NULL DEFAULT FALSE;
