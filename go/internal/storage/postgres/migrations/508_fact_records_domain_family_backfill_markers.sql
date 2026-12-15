-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR2b: durable readiness marker and resumable DB-cursor
-- progress tables for the online chunked fact_records.domain_family backfill.
--
-- Locking & PreSync safety:
-- - Zero DDL lock or index creation on fact_records (backfill keyset-scans
--   fact_records_pkey with fact_id > $cursor AND domain_family IS NULL).
-- - Idempotent CREATE TABLE IF NOT EXISTS for markers and progress tables.

CREATE TABLE IF NOT EXISTS fact_records_domain_family_backfill_markers (
    marker_name TEXT PRIMARY KEY,
    contract_version INT NOT NULL DEFAULT 1,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS fact_records_domain_family_backfill_progress (
    marker_name TEXT PRIMARY KEY,
    cursor_fact_id TEXT NOT NULL DEFAULT '',
    sweep_rows_updated BIGINT NOT NULL DEFAULT 0,
    sweep_number INT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
