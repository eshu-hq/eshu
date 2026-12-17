-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Singleton full-resweep watermark for collector_evidence_summary (#12925).
-- The reducer maintainer refreshes only changed scopes every cadence and runs
-- the full fact_records resweep as a periodic backstop; this row records when
-- the last full resweep committed so the maintainer knows when the backstop is
-- due. Only RebuildAllCollectorEvidence writes it; the incremental refresh
-- advances collector_evidence_summary_materialization.materialized_at only.
--
-- A separate table instead of ALTER TABLE ... ADD COLUMN on
-- collector_evidence_summary_materialization: every running full resweep holds
-- ROW EXCLUSIVE on that table for its whole statement (minutes at
-- production scale, through its watermark CTE), so the ADD COLUMN's ACCESS EXCLUSIVE
-- would wait behind it, exhaust the 5 s schema lock_timeout and its retry
-- budget, and queue watermark readers behind it while it waits. CREATE TABLE
-- IF NOT EXISTS takes no lock on any existing table. fillfactor = 50 keeps the
-- watermark update HOT on its single heap page, like migration 519.
CREATE TABLE IF NOT EXISTS collector_evidence_summary_full_materialization (
    singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1),
    full_materialized_at TIMESTAMPTZ NOT NULL
) WITH (fillfactor = 50);
