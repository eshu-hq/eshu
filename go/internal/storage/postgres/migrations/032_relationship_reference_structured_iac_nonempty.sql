-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Add crossplane_packages_nonempty and cloudformation_nonempty to
-- relationship_reference_candidate_keys so the deferred relationship-family
-- load can admit arbitrary-path YAML file facts whose parser captured a
-- non-empty parsed_file_data.crossplane_packages array, or a non-empty
-- CloudFormation bucket, through a sidecar UNION ALL, without changing the
-- v2 fact_records partial-index predicate.
--
-- This file is metadata-only DDL. ADD COLUMN ... NOT NULL DEFAULT FALSE is
-- an O(1) catalog change on PostgreSQL 11+ and does not rewrite the table.
-- Do not combine it with an UPDATE: ALTER TABLE takes AccessExclusiveLock,
-- and a following unbatched UPDATE ... FROM fact_records would hold that
-- lock for the whole rewrite.
--
-- No backfill UPDATE is required. Pre-existing sidecar rows keep DEFAULT
-- FALSE until the next source repository generation commit, when the
-- relationship-reference key writer sets the flags from the structured
-- payload. relationship_reference_candidate_keys_partition_idx already
-- leads with (scope_id, generation_id), so the sidecar UNION ALL arm does
-- not need a new partial index on these booleans.
--
-- The YAML parser serializes empty arrays into every YAML file, so only a
-- non-empty bucket counts. No new fact_records payload JSONB index is added.

ALTER TABLE relationship_reference_candidate_keys
    ADD COLUMN IF NOT EXISTS crossplane_packages_nonempty BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS cloudformation_nonempty BOOLEAN NOT NULL DEFAULT FALSE;
