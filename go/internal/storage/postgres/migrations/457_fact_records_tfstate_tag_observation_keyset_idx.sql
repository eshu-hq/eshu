-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12307: partial keyset B-tree index backing CrossStackStore tag-observation
-- probes (crossStackTagObservationsSQL) so per-generation pagination seeks
-- directly on (scope_id, generation_id, fact_id) without sorting an entire
-- state generation on every page.
--
-- Single statement so the migration runner lifts lock_timeout for CONCURRENTLY (#7004).
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_tfstate_tag_observation_keyset_idx
    ON fact_records (scope_id, generation_id, fact_id)
    WHERE fact_kind = 'terraform_state_tag_observation'
      AND is_tombstone = FALSE;
