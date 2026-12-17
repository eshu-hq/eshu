-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12926: teach the planner that the shared_projection_intents run key is
-- functionally dependent, so the code-reachability loader's per-domain
-- completed_at probe keeps its backward index-tip plan.
--
-- The loader (listPendingCodeReachabilityInputsSQL in
-- storage/postgres/code/reachability) probes every ready run with equality on
-- scope_id, acceptance_unit_id, source_run_id, generation_id, and
-- projection_domain. These columns move together per repository run, but
-- without extended statistics the planner multiplies their selectivities.
-- In the QA environment (4.46M rows; n_distinct 430 / 429 / 895 / 1,259 / 8) that
-- product is far below one row, so every probe is estimated at rows=1. At
-- rows=1 a LIMIT-1 tip of migration 179's acceptance_completed_idx saves
-- nothing on paper, it ties with migration 008's acceptance_lookup_idx heap
-- walk, and the QA environment took the heap walk: the loader was the #2 DataFileRead
-- consumer (867 GB over 1,228 calls, 18.2 s mean).
--
-- Measured on PostgreSQL 18.7, production DDL, 1.03M intents over 500
-- repositories (n_distinct 497 / 497 / 1,459 / 1,459 / 7), 93% all-visible:
-- one per-domain probe arm was priced 8.58 by both paths without this
-- object (an exact tie); with it the estimate is 294 rows (actual ~300) and
-- the tip is priced 0.59 against 39.89 for the next path. ndistinct and mcv
-- moved nothing measurable (298 against 294 rows), and ndistinct only feeds
-- GROUP BY estimates, so the object is dependencies-only, as migration 165
-- found for graph_projection_phase_state. No index is added: migration 179
-- already holds the probe's exact key order.
--
-- CREATE STATISTICS takes SHARE UPDATE EXCLUSIVE on the table (it waits for
-- an in-flight autovacuum or DDL, never blocks reads or writes). ANALYZE
-- takes the same lock, samples a fixed row count, and populates the object
-- so the first loader poll after bootstrap plans correctly; autovacuum keeps
-- it current afterwards. IF NOT EXISTS for rerun safety. A new file per
-- issue #7002: never edit an applied migration.
CREATE STATISTICS IF NOT EXISTS shared_projection_intents_acceptance_domain_stats
    (dependencies) ON scope_id, acceptance_unit_id, source_run_id, generation_id, projection_domain
    FROM shared_projection_intents;
ANALYZE shared_projection_intents;
