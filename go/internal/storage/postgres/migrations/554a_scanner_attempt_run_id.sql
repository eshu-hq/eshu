-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #13294: additive metadata-only run_id column on scanner_image_target_attempts
-- so split claim-plane (ADR-0001) pending-attempt reconciliation can query
-- workflow.v1 GetRunStatus(run_id) without joining public.workflow_runs.
--
-- Split from 554b (#7961): table-locking DDL (ALTER TABLE) must not share a
-- migration file with bulk DML (INSERT ... SELECT into role_acl_inventory).
-- Constant NOT NULL DEFAULT '' avoids table rewrites on PostgreSQL 11+.
-- Rollback: pre-554 binaries ignore run_id (constant DEFAULT '').

ALTER TABLE public.scanner_image_target_attempts
    ADD COLUMN IF NOT EXISTS run_id TEXT NOT NULL DEFAULT '';
