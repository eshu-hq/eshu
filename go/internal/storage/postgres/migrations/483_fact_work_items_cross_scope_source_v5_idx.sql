-- #12462: widen the cross-scope completion fanout consumer lookup index to
-- cover cloud_resource_ownership_correlation (which depends on
-- aws_resource_materialization, ci_cd_run_correlation,
-- container_image_identity, workload_cloud_relationship_materialization, and
-- workload_materialization).
--
-- Mirrors migrations 449 and 463: a new partial index name avoids rebuilding
-- the index on every bootstrap; migration 483 drops
-- fact_work_items_cross_scope_source_v4_idx concurrently once. Sole-statement
-- file for CONCURRENTLY execution.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_cross_scope_source_v5_idx
    ON fact_work_items (
        domain, scope_id, generation_id, status, work_item_id
    )
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running', 'succeeded')
      AND domain IN ('ci_cd_run_correlation', 'cloud_resource_ownership_correlation', 'cloudflare_resource_materialization', 'code_value_flow_refresh', 'dns_record_materialization', 'supply_chain_impact');
