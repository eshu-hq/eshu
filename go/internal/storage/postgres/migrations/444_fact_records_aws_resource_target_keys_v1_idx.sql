-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12221: partial GIN index backing RelationshipTargetStore.LoadSiblingTargets
-- over live aws_resource facts without per-scope heap scans or
-- jsonb_array_elements_text SubPlans.
--
-- CONCURRENTLY with one statement so ApplyBootstrap builds without blocking
-- fact_records writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_aws_resource_target_keys_v1_idx
    ON fact_records USING GIN (eshu_aws_resource_target_keys_v1(payload))
    WHERE fact_kind = 'aws_resource'
      AND is_tombstone = FALSE;
