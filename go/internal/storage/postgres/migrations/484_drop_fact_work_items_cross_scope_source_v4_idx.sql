-- #12462: drop the superseded v4 completion consumer-intent index after
-- migration 482 builds fact_work_items_cross_scope_source_v5_idx.
-- Sole-statement file for DROP INDEX CONCURRENTLY execution.
DROP INDEX CONCURRENTLY IF EXISTS fact_work_items_cross_scope_source_v4_idx;
