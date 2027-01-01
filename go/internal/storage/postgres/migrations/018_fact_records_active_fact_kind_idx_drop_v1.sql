-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Drop the v1 fact_records_active_fact_kind_idx parent (and its attached
-- partition leaves from migrations 008-017) before rebuilding without the
-- leading constant partition key domain_family (eshu-hq/eshu#13789). On every
-- list partition, domain_family has n_distinct=1 and correlation=1.0, which
-- caused PostgreSQL 18 btcostestimate to price a random Index Scan on the
-- supply_chain leaf below Bitmap Index Scan on narrower partial anchors.
-- Catalog lookup is current_schema()-qualified and checks pg_get_indexdef so
-- search_path fallback cannot drop another schema's index and replaying this
-- block on an already-upgraded v2 index is a safe no-op.
DO $migration$
DECLARE
    parent_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NOT NULL AND pg_get_indexdef(parent_idx) LIKE '%(domain_family,%' THEN
        EXECUTE format('DROP INDEX %I.%I', current_schema(), 'fact_records_active_fact_kind_idx');
    END IF;
END
$migration$;
