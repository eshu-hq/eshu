-- #12303: widen the cross-scope completion fanout consumer lookup index to
-- cover cloudflare_resource_materialization (which depends on
-- aws_resource_materialization and gcp_resource_materialization).
--
-- Mirrors migration 449: a new partial index name avoids rebuilding the index on
-- every bootstrap; migration 463 drops fact_work_items_cross_scope_source_v3_idx
-- concurrently once. Sole-statement file for CONCURRENTLY execution.
CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_cross_scope_source_v4_idx
    ON fact_work_items (
        domain, scope_id, generation_id, status, work_item_id
    )
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running', 'succeeded')
      AND domain IN ('ci_cd_run_correlation', 'cloudflare_resource_materialization', 'code_value_flow_refresh', 'dns_record_materialization', 'supply_chain_impact');
