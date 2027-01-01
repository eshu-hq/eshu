-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Attach each concurrently built v2 leaf index to the partitioned parent
-- fact_records_active_fact_kind_idx (eshu-hq/eshu#13789, Refs #13745). Catalog
-- lookups are current_schema()-qualified so search_path fallback to public
-- cannot attach or skip the wrong schema's indexes. Each ATTACH is idempotent
-- when already attached, fails closed with RAISE EXCEPTION if the parent or
-- expected leaf index is missing, and verifies indisvalid on the parent after
-- all eight attachments complete.

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_cloud_infra_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_cloud_infra_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_cloud_infra_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_code_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_code_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_code_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_documentation_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_documentation_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_documentation_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_identity_secrets_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_identity_secrets_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_identity_secrets_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_kubernetes_runtime_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_kubernetes_runtime_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_kubernetes_runtime_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_operations_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_operations_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_operations_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_reducer_derived_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_reducer_derived_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_reducer_derived_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    leaf_idx regclass;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    leaf_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_supply_chain_active_fact_kind_idx'));
    IF leaf_idx IS NULL THEN
        RAISE EXCEPTION 'missing leaf index %.fact_records_supply_chain_active_fact_kind_idx', current_schema();
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_inherits WHERE inhparent = parent_idx AND inhrelid = leaf_idx
    ) THEN
        ALTER INDEX fact_records_active_fact_kind_idx ATTACH PARTITION fact_records_supply_chain_active_fact_kind_idx;
    END IF;
END
$migration$;

DO $migration$
DECLARE
    parent_idx regclass;
    parent_valid boolean;
BEGIN
    parent_idx := to_regclass(format('%I.%I', current_schema(), 'fact_records_active_fact_kind_idx'));
    IF parent_idx IS NULL THEN
        RAISE EXCEPTION 'missing parent index %.fact_records_active_fact_kind_idx', current_schema();
    END IF;
    SELECT indisvalid INTO parent_valid FROM pg_index WHERE indexrelid = parent_idx;
    IF NOT COALESCE(parent_valid, FALSE) THEN
        RAISE EXCEPTION 'parent index %.fact_records_active_fact_kind_idx is not valid after attaching all leaves', current_schema();
    END IF;
END
$migration$;
