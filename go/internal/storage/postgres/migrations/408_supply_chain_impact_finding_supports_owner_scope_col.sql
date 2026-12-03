-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11943 Stage 1: add catalog-only O(1) constant-default owner_scope_id
-- attribution to supply_chain_impact_finding_supports (zero table rewrite on
-- PostgreSQL 11+). Sole statement so the ACCESS EXCLUSIVE lock never spans
-- other DDL. Supporting partial indexes are built concurrently in 411 and 412.
ALTER TABLE supply_chain_impact_finding_supports
    ADD COLUMN IF NOT EXISTS owner_scope_id TEXT NOT NULL DEFAULT '';
