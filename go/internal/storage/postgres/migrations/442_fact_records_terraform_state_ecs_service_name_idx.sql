-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12221: partial expression B-tree index on fact_records for active
-- terraform_state_resource aws_ecs_service lookups by trimmed attributes.name
-- (ECSTfstateStore.ListECSTfstateClaims). Avoids scanning unrelated
-- terraform_state_resource rows across all scopes and retained generations.
--
-- CONCURRENTLY with one statement so ApplyBootstrap builds without taking a
-- table write lock; an interrupted invalid build is dropped before retry by
-- concurrentIndexNamesForInvalidCleanup.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_terraform_state_ecs_service_name_idx
    ON fact_records ((btrim(COALESCE(payload->'attributes'->>'name', ''))))
    WHERE fact_kind = 'terraform_state_resource'
      AND is_tombstone = FALSE
      AND payload->>'type' = 'aws_ecs_service';
