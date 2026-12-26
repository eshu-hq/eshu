-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #13319: additive metadata-only scan_generation_id column on
-- scanner_image_target_attempts so split claim-plane (ADR-0001) worker
-- authorization (authorize_scanner_attempt_v2) validates and returns the
-- DB-pinned scan generation instead of echoing caller input or joining
-- public.workflow_work_items.
--
-- Split from 555b (#7961): table-locking DDL (ALTER TABLE) must not share a
-- migration file with bulk DML (INSERT ... SELECT into role_acl_inventory).
-- Constant NOT NULL DEFAULT '' avoids table rewrites on PostgreSQL 11+.
-- Rollback: pre-555 binaries ignore scan_generation_id (constant DEFAULT '').

ALTER TABLE public.scanner_image_target_attempts
    ADD COLUMN IF NOT EXISTS scan_generation_id TEXT NOT NULL DEFAULT '';
