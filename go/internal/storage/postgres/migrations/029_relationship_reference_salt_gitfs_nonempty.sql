-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Add salt_gitfs_nonempty to relationship_reference_candidate_keys so the
-- deferred relationship-family sidecar can admit YAML file facts whose
-- parser captured a non-empty parsed_file_data.salt_gitfs_remotes array.
-- Structured Salt extraction covers YAML-admitted Salt configs (*.yaml /
-- *.yml). Non-YAML master.d/*.conf and extensionless master files remain
-- raw_text in eshu-parser and never populate this flag.
--
-- No new fact_records payload JSONB index is added: sqlguard bans new
-- fact_records payload expression indexes, and keyed deferred loads admit
-- these rows through the sidecar flag. The payload candidate predicate
-- still carries the structured arm so legacy rows without a sidecar key
-- remain visible.
--
-- ADD COLUMN IF NOT EXISTS is idempotent. The following UPDATE backfills
-- existing sidecar rows from the fact payload; it is a no-op on replay
-- once every matching row is already true.

ALTER TABLE relationship_reference_candidate_keys
    ADD COLUMN IF NOT EXISTS salt_gitfs_nonempty boolean DEFAULT false NOT NULL;

UPDATE relationship_reference_candidate_keys AS ref
SET salt_gitfs_nonempty = TRUE
FROM fact_records AS fact
WHERE fact.fact_id = ref.fact_id
  AND jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'salt_gitfs_remotes') = 'array'
  AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'salt_gitfs_remotes') > 0
  AND ref.salt_gitfs_nonempty = FALSE;
