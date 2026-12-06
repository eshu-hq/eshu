-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq
-- NO_TRANSACTION

-- #11943 Stage 2B-1: partial btree backing active Stage 2B-1 backfill
-- work-item probes in HasPendingStage2B1BackfillWork and CutoverPrereqsReady
-- without scanning active/pending/retrying reducer queue rows. Single
-- statement for CONCURRENTLY build.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_supply_chain_stage2b1_backfill_active_idx
    ON fact_work_items (work_item_id)
    WHERE stage = 'reducer'
      AND domain = 'supply_chain_impact'
      AND status IN ('pending', 'claimed', 'running', 'retrying')
      AND payload->>'stage2b1_backfill' = 'true';
