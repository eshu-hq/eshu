-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12307: partial expression B-tree index backing CrossStackStore managed
-- resource-type probes for normalized tag correlation
-- (crossStackTagStateResourcesSQL) across live state resources without
-- scanning retained generations sequentially.
--
-- CONCURRENTLY with one statement so ApplyBootstrap builds without blocking
-- fact_records writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_managed_type_idx
    ON fact_records ((lower(btrim(COALESCE(payload->>'type', '')))), scope_id, fact_id ASC)
    WHERE fact_kind = 'terraform_state_resource'
      AND is_tombstone = FALSE
      AND COALESCE(payload->>'mode', '') = 'managed';
