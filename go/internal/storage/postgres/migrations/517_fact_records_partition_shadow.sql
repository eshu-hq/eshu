-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR4a (part 2): online shadow LIST-partition staging for
-- fact_records plus the delta-capture function that keeps the shadow current
-- while the Go backfill copies.
--
-- This file is pure DDL (zero bulk DML, #7961): three current-schema side
-- tables, the shadow partitioned parent with exactly the 8 fixed LIST leaf
-- partitions (no DEFAULT partition), and the SECURITY DEFINER
-- delta-capture function (the trigger that fires it lives in 517b: the
-- lock-shape gate reads migration-time EXECUTE of DML text plus locking
-- CREATE TRIGGER as lock-through-DML in one file, so they split the way
-- 515/516 did). The Go online backfill
-- (partitionbackfill.RunPass) owns the copy, the dynamic
-- leaf-local secondary-index build, the delta drain, and the equivalence
-- verification; migration 518 owns the atomic cutover swap.
--
-- Schema placement: when current_schema() = 'public' the shadow parent and
-- its leaves live in eshu_partition_stage (created here) under their
-- canonical final names (fact_records / fact_records_<family>), so 518's
-- SET SCHEMA public needs zero index renames. In any other schema
-- (isolated test schemas whose roles may lack CREATE SCHEMA) the shadow
-- lives beside live fact_records as fact_records_partition_shadow (+
-- fact_records_partition_shadow_<family> leaves).
--
-- Shadow shape: the exact 18 live columns (003 + 506 + 515: names, types,
-- defaults, NOT NULLs), sole PRIMARY KEY (domain_family, fact_id) -- the
-- only unique index on the shadow, so the #12897 dual-unique-index 23505
-- hazard cannot recur -- and CONSTRAINT
-- fact_records_domain_family_matches_kind_chk CHECK (domain_family =
-- fact_domain_family(fact_kind)). Each leaf carries 279's autovacuum
-- reloptions (PG18 forbids autovacuum reloptions on relkind = 'p'
-- parents). No outbound FKs, no secondary indexes, and none of the 8
-- production row triggers are attached here: FKs and secondary indexes are
-- built by the Go Phase 2 after the bulk copy, and 518 attaches the
-- production triggers atomically at cutover.
--
-- Post-cutover idempotency: every DO block below returns at once when live
-- fact_records already has relkind = 'p', so re-applying this file after
-- 518's swap is a clean no-op. The three side tables are CREATE TABLE IF
-- NOT EXISTS and likewise no-op.
--
-- Lock profile: CREATE TABLE IF NOT EXISTS on new relations (uncontended),
-- CREATE SCHEMA IF NOT EXISTS (public branch only, catalog-only), and one
-- CREATE OR REPLACE FUNCTION plus REVOKE (catalog-only, bounded by the
-- migrator's lock_timeout and retry). The guarded CREATE TRIGGER lives in
-- 517b (SHARE ROW EXCLUSIVE once, zero lock on re-apply). No heap scan, no
-- rewrite, no CONCURRENTLY.
--
-- Least privilege: the capture function is SECURITY DEFINER with
-- SET search_path = '' and has the delta-table schema baked into its body
-- at migration time (EXECUTE format ... current_schema()), so writers
-- holding only INSERT/UPDATE/SELECT on fact_records
-- (eshu_api_supply_chain_suppression_write, typed-source-producer) never
-- hit 42501, in public and in isolated schemas alike. There is zero
-- runtime dynamic SQL: the body is five static INSERT statements, so the
-- function can only ever write this schema's own delta table even if
-- attached elsewhere. EXECUTE on the function is revoked from PUBLIC at
-- once: PostgreSQL checks it only at CREATE TRIGGER time, never at DML
-- fire time, so the pre-cutover trigger keeps firing for least-privilege
-- writers while no unprivileged role can attach the function to its own
-- table. Migration 517b attaches the guarded trigger that fires it.

CREATE TABLE IF NOT EXISTS fact_records_partition_backfill_markers (
    marker_name TEXT PRIMARY KEY,
    contract_version TEXT NOT NULL,
    completed_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS fact_records_partition_backfill_progress (
    marker_name TEXT PRIMARY KEY,
    phase TEXT NOT NULL DEFAULT 'copy',
    cursor_fact_id TEXT NOT NULL DEFAULT '',
    rows_copied BIGINT NOT NULL DEFAULT 0,
    deltas_replayed BIGINT NOT NULL DEFAULT 0,
    indexes_built INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS fact_records_partition_delta (
    seq BIGSERIAL PRIMARY KEY,
    domain_family TEXT NOT NULL,
    fact_id TEXT NOT NULL,
    op CHAR(1) NOT NULL CHECK (op IN ('I', 'U', 'D')),
    captured_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $partition_shadow$
BEGIN
    IF (SELECT relkind FROM pg_class WHERE oid = 'fact_records'::regclass) = 'p' THEN
        RETURN;
    END IF;
    IF current_schema() = 'public' THEN
        CREATE SCHEMA IF NOT EXISTS eshu_partition_stage;
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records (
            fact_id TEXT,
            scope_id TEXT NOT NULL,
            generation_id TEXT NOT NULL,
            fact_kind TEXT NOT NULL,
            stable_fact_key TEXT NOT NULL,
            schema_version TEXT NOT NULL DEFAULT '0.0.0',
            collector_kind TEXT NOT NULL DEFAULT 'unknown',
            fencing_token BIGINT NOT NULL DEFAULT 0,
            source_confidence TEXT NOT NULL DEFAULT 'unknown',
            source_system TEXT NOT NULL,
            source_fact_key TEXT NOT NULL,
            source_uri TEXT NULL,
            source_record_id TEXT NULL,
            observed_at TIMESTAMPTZ NOT NULL,
            ingested_at TIMESTAMPTZ NOT NULL,
            is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
            payload JSONB NOT NULL DEFAULT '{}'::jsonb,
            domain_family TEXT NOT NULL,
            PRIMARY KEY (domain_family, fact_id),
            CONSTRAINT fact_records_domain_family_matches_kind_chk CHECK (domain_family = fact_domain_family(fact_kind))
        ) PARTITION BY LIST (domain_family);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_code PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('code') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_documentation PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('documentation') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_cloud_infra PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('cloud_infra') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_identity_secrets PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('identity_secrets') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_kubernetes_runtime PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('kubernetes_runtime') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_supply_chain PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('supply_chain') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_operations PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('operations') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS eshu_partition_stage.fact_records_reducer_derived PARTITION OF eshu_partition_stage.fact_records FOR VALUES IN ('reducer_derived') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
    ELSE
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow (
            fact_id TEXT,
            scope_id TEXT NOT NULL,
            generation_id TEXT NOT NULL,
            fact_kind TEXT NOT NULL,
            stable_fact_key TEXT NOT NULL,
            schema_version TEXT NOT NULL DEFAULT '0.0.0',
            collector_kind TEXT NOT NULL DEFAULT 'unknown',
            fencing_token BIGINT NOT NULL DEFAULT 0,
            source_confidence TEXT NOT NULL DEFAULT 'unknown',
            source_system TEXT NOT NULL,
            source_fact_key TEXT NOT NULL,
            source_uri TEXT NULL,
            source_record_id TEXT NULL,
            observed_at TIMESTAMPTZ NOT NULL,
            ingested_at TIMESTAMPTZ NOT NULL,
            is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
            payload JSONB NOT NULL DEFAULT '{}'::jsonb,
            domain_family TEXT NOT NULL,
            PRIMARY KEY (domain_family, fact_id),
            CONSTRAINT fact_records_domain_family_matches_kind_chk CHECK (domain_family = fact_domain_family(fact_kind))
        ) PARTITION BY LIST (domain_family);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_code PARTITION OF fact_records_partition_shadow FOR VALUES IN ('code') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_documentation PARTITION OF fact_records_partition_shadow FOR VALUES IN ('documentation') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_cloud_infra PARTITION OF fact_records_partition_shadow FOR VALUES IN ('cloud_infra') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_identity_secrets PARTITION OF fact_records_partition_shadow FOR VALUES IN ('identity_secrets') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_kubernetes_runtime PARTITION OF fact_records_partition_shadow FOR VALUES IN ('kubernetes_runtime') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_supply_chain PARTITION OF fact_records_partition_shadow FOR VALUES IN ('supply_chain') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_operations PARTITION OF fact_records_partition_shadow FOR VALUES IN ('operations') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
        CREATE TABLE IF NOT EXISTS fact_records_partition_shadow_reducer_derived PARTITION OF fact_records_partition_shadow FOR VALUES IN ('reducer_derived') WITH (autovacuum_vacuum_scale_factor = 0.02, autovacuum_vacuum_insert_scale_factor = 0.05);
    END IF;
END;
$partition_shadow$;

DO $partition_delta_function$
BEGIN
    IF (SELECT relkind FROM pg_class WHERE oid = 'fact_records'::regclass) = 'p' THEN
        RETURN;
    END IF;
    -- Static schema binding (Wave 25B P0 #1): current_schema() is baked
    -- into the function body once, at migration time, via the one
    -- positional %1$I argument. The installed body holds five static
    -- schema-qualified INSERT statements and zero runtime EXECUTE, so the
    -- function can only ever write this schema's own delta table.
    EXECUTE format($ddl$
        CREATE OR REPLACE FUNCTION %1$I.fact_records_capture_partition_delta()
        RETURNS trigger
        LANGUAGE plpgsql
        SECURITY DEFINER
        SET search_path = ''
        AS $function$
        BEGIN
            IF TG_OP = 'INSERT' THEN
                INSERT INTO %1$I.fact_records_partition_delta (domain_family, fact_id, op)
                VALUES (NEW.domain_family, NEW.fact_id, 'I');
                RETURN NEW;
            ELSIF TG_OP = 'DELETE' THEN
                INSERT INTO %1$I.fact_records_partition_delta (domain_family, fact_id, op)
                VALUES (OLD.domain_family, OLD.fact_id, 'D');
                RETURN OLD;
            ELSIF TG_OP = 'UPDATE' THEN
                IF OLD.domain_family IS DISTINCT FROM NEW.domain_family OR OLD.fact_id IS DISTINCT FROM NEW.fact_id THEN
                    INSERT INTO %1$I.fact_records_partition_delta (domain_family, fact_id, op)
                    VALUES (OLD.domain_family, OLD.fact_id, 'D');
                    INSERT INTO %1$I.fact_records_partition_delta (domain_family, fact_id, op)
                    VALUES (NEW.domain_family, NEW.fact_id, 'U');
                ELSE
                    INSERT INTO %1$I.fact_records_partition_delta (domain_family, fact_id, op)
                    VALUES (NEW.domain_family, NEW.fact_id, 'U');
                END IF;
                RETURN NEW;
            END IF;
            RETURN NULL;
        END;
        $function$;
        $ddl$, current_schema());
    -- Least privilege (Wave 25B P0 #1): PostgreSQL checks EXECUTE on a
    -- trigger function only at CREATE TRIGGER time, never at DML fire
    -- time, so revoking it from PUBLIC keeps the pre-cutover trigger
    -- firing for least-privilege writers while no unprivileged role can
    -- attach this SECURITY DEFINER function to its own table.
    EXECUTE format('REVOKE ALL ON FUNCTION %I.fact_records_capture_partition_delta() FROM PUBLIC', current_schema());
END;
$partition_delta_function$;
