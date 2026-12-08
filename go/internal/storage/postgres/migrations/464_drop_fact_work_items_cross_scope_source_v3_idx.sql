-- #12303: drop the superseded v3 completion consumer-intent index after
-- migration 462 builds fact_work_items_cross_scope_source_v4_idx.
-- Sole-statement file for DROP INDEX CONCURRENTLY execution.
DROP INDEX CONCURRENTLY IF EXISTS fact_work_items_cross_scope_source_v3_idx;
