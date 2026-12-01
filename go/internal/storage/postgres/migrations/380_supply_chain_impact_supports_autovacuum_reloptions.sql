-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11905 (Refs #11867, #11120): tune supply_chain_impact_finding_supports
-- autovacuum scale factors so visibility-map maintenance keeps TOP-1,
-- full-sweep, and key-presence probes on Index Only Scan with Heap Fetches: 0
-- over supply_chain_impact_finding_supports_covering_winner_idx.
--
-- With the server default 0.2 scale factors, autovacuum waits for 20% dead
-- tuples or 20% inserts before refreshing the visibility map on a multi-million
-- row supports table. Unmarked all-visible pages force heap fetches during
-- Index Only Scan and push planner cost onto heap-fetching paths. Lowering
-- both autovacuum_vacuum_scale_factor and autovacuum_vacuum_insert_scale_factor
-- to 0.02 triggers visibility-map maintenance at 2% churn on both delete/update
-- and insert-heavy waves.
--
-- Deliberately not set, because each is an unmeasured theory here:
-- autovacuum_analyze_scale_factor (autoanalyze is not the defect),
-- autovacuum_vacuum_cost_delay and autovacuum_vacuum_cost_limit (server
-- defaults size the pass), and any toast.* parameter (TOAST inherits defaults
-- when unset).
--
-- SET on autovacuum storage parameters takes SHARE UPDATE EXCLUSIVE. That lock
-- does not conflict with INSERT, UPDATE, DELETE, or SELECT, and changes only
-- the catalog with no table rewrite. It cancels a running ordinary autovacuum
-- after deadlock_timeout (1 s default) and waits only on anti-wraparound
-- autovacuum, manual VACUUM/ANALYZE, or concurrent index DDL (bounded by the
-- migrator's lock_timeout and retry budget). Ordered strictly after migration
-- 379 so the concurrent drop completes before this catalog update. Keep this
-- the only statement in the file; a later migration can RESET both parameters
-- if ever needed.
ALTER TABLE supply_chain_impact_finding_supports SET (
    autovacuum_vacuum_scale_factor = 0.02,
    autovacuum_vacuum_insert_scale_factor = 0.02
);
