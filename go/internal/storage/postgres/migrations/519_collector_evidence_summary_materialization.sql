-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Singleton resweep watermark for collector_evidence_summary so periodic
-- resweeps use write-on-change (WHERE ... IS DISTINCT FROM ...) without
-- rewriting every unchanged summary row just to advance materialized_at.
-- fillfactor = 50 leaves free space on the single heap page so every 60s
-- watermark update stays HOT.
CREATE TABLE IF NOT EXISTS collector_evidence_summary_materialization (
    singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1),
    materialized_at TIMESTAMPTZ NOT NULL
) WITH (fillfactor = 50);
