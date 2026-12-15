-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11941 Wave 16A (PR3): partial concurrent index over live reducer work items
-- belonging to NVD baseline scopes (vuln-intel://nvd/_baseline/).
--
-- gate_waited_generations in claimReducerWorkBatchQuery and
-- NVDBaselineUndrainedGenerationsQuery both embed
-- vulnerabilitystore.NVDBaselineUndrainedGenerationRowsSQL. Without a partial
-- index restricting fact_work_items to NVD baseline scopes, PostgreSQL scans
-- every active reducer row in fact_work_items on every ClaimBatch call just to
-- check the handful of live NVD baseline rows.
--
-- Lock profile: single-statement concurrent index build runs in autocommit
-- mode and takes SHARE UPDATE EXCLUSIVE on fact_work_items, never blocking
-- concurrent claims, enqueues, or acks on live deployments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_nvd_baseline_live_idx
    ON fact_work_items (scope_id COLLATE "C", generation_id)
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      AND generation_id <> ''
      AND strpos(scope_id, 'vuln-intel://nvd/_baseline/') = 1;
