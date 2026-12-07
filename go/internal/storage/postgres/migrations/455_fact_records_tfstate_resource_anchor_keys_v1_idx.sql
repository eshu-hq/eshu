-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12307: partial GIN index backing CrossStackStore ID, name, and physical
-- correlation-anchor probes (crossStackIDAndAnchorSQL) across live state
-- resources without scanning fact_records sequentially.
--
-- CONCURRENTLY with one statement so ApplyBootstrap builds without blocking
-- fact_records writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_tfstate_resource_anchor_keys_v1_idx
    ON fact_records USING GIN (eshu_tfstate_resource_anchor_keys_v1(payload))
    WHERE fact_kind = 'terraform_state_resource'
      AND is_tombstone = FALSE
      AND COALESCE(payload->>'type', '') <> 'terraform_remote_state';
