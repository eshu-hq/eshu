-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Drop the v1 fact_records_active_fact_kind_idx parent and any attached or
-- detached v1 partition leaves (migrations 008-017) before rebuilding without
-- the leading constant partition key domain_family (eshu-hq/eshu#13789). On
-- every list partition, domain_family has n_distinct=1 and correlation=1.0,
-- which caused PostgreSQL 18 btcostestimate to price a random Index Scan on
-- the supply_chain leaf below Bitmap Index Scan on narrower partial anchors.
-- Catalog lookups are current_schema()-qualified and check pg_get_indexdef so
-- search_path fallback cannot drop another schema's index, any detached v1
-- leaf left behind by an interrupted 009-016 bootstrap is cleared before
-- 020-027 run, and replaying this block on an already-upgraded v2 index is a
-- safe no-op.
DO $migration$
DECLARE
    parent_idx regclass;
    leaf_name text;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NOT NULL AND pg_get_indexdef(parent_idx) LIKE '%(domain_family,%' THEN
        EXECUTE format('DROP INDEX %I.%I', current_schema(), 'fact_records_active_fact_kind_idx');
    END IF;
    FOREACH leaf_name IN ARRAY ARRAY[
        'fact_records_cloud_infra_active_fact_kind_idx',
        'fact_records_code_active_fact_kind_idx',
        'fact_records_documentation_active_fact_kind_idx',
        'fact_records_identity_secrets_active_fact_kind_idx',
        'fact_records_kubernetes_runtime_active_fact_kind_idx',
        'fact_records_operations_active_fact_kind_idx',
        'fact_records_reducer_derived_active_fact_kind_idx',
        'fact_records_supply_chain_active_fact_kind_idx'
    ] LOOP
        leaf_idx := to_regclass(format('%I.%I', current_schema(), leaf_name));
        IF leaf_idx IS NOT NULL AND pg_get_indexdef(leaf_idx) LIKE '%(domain_family,%' THEN
            EXECUTE format('DROP INDEX %I.%I', current_schema(), leaf_name);
        END IF;
    END LOOP;
END
$migration$;
