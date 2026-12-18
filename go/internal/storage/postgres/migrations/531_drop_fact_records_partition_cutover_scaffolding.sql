-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12920 (Wave 47B-1): drop the post-soak #11944 fact_records partition
-- cutover scaffolding. Owner authorization for the post-soak cleanup is
-- recorded on #12920; the rollback heap kept by 524 is no longer needed.
--
-- Objects reaped (all created by 517/517b/524, none read or written by any
-- live code path after this change deletes the partitionbackfill package):
--   * trigger fact_records_partition_delta_capture_trg (517b; already
--     dropped by 524's swap, dropped here only if a probe finds it)
--   * function fact_records_capture_partition_delta() (517, current schema)
--   * tables fact_records_partition_delta,
--     fact_records_partition_backfill_markers,
--     fact_records_partition_backfill_progress (517, current schema)
--   * isolated-schema shadow parent fact_records_partition_shadow with its
--     leaves and rollback heap fact_records_cutover_old (517/524; on a
--     completed cutover both were renamed away, so these are no-ops)
--   * schemas eshu_partition_cutover_old and eshu_partition_stage with any
--     contents (517/524, public path only; 524's fresh path already drops
--     them, a populated cutover leaves the rollback heap in
--     eshu_partition_cutover_old until this migration)
--
-- Fail closed pre-cutover: the block refuses unless live fact_records in
-- the current schema is already the partitioned parent (relkind = 'p'), so
-- an out-of-order apply can never destroy staging a pending 524 still
-- needs. In bootstrap order 524 always runs first, so the guard passes on
-- every supported path (fresh, populated, and post-cutover re-apply).
--
-- The two staging schemas are database-global and only ever created on the
-- public path, so they are dropped only when current_schema() = 'public';
-- an isolated test schema must never reap another schema's staging.
--
-- Idempotency: every drop is IF EXISTS and the trigger drop is probed via
-- pg_trigger first, so a re-apply after all objects are gone is a no-op
-- that takes no lock on live fact_records.
--
-- Lock profile (#7002/#7961): pure DDL, zero DML. ACCESS EXCLUSIVE only on
-- the dropped cutover-only relations, which have no live readers or
-- writers; one SHARE ROW EXCLUSIVE on fact_records only when the probe
-- finds the delta trigger still attached. No heap scan, no rewrite, no
-- CONCURRENTLY. DROP SCHEMA ... CASCADE on a populated public install
-- drops the rollback heap and its indexes with it.

DO $partition_cutover_cleanup$
DECLARE
    v_live_oid OID;
BEGIN
    v_live_oid := to_regclass(format('%I.fact_records', current_schema()));
    IF v_live_oid IS NULL THEN
        RAISE EXCEPTION 'fact_records partition cutover cleanup refused: %.fact_records is absent (apply the fact_records migrations first)', current_schema();
    END IF;
    IF (SELECT relkind FROM pg_class WHERE oid = v_live_oid) <> 'p' THEN
        RAISE EXCEPTION 'fact_records partition cutover cleanup refused: %.fact_records is not partitioned yet (apply migration 524 first)', current_schema();
    END IF;

    -- Guarded DROP TRIGGER: probe first so a post-cutover re-apply takes
    -- zero lock on live fact_records (524 already dropped the trigger).
    IF EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = v_live_oid
          AND tgname = 'fact_records_partition_delta_capture_trg'
          AND NOT tgisinternal
    ) THEN
        EXECUTE format('DROP TRIGGER fact_records_partition_delta_capture_trg ON %I.fact_records', current_schema());
    END IF;

    -- The SECURITY DEFINER capture function lives in the schema that ran
    -- 517, which is this migration's current schema.
    EXECUTE format('DROP FUNCTION IF EXISTS %I.fact_records_capture_partition_delta() CASCADE', current_schema());

    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_delta CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_backfill_progress CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_backfill_markers CASCADE', current_schema());

    -- Isolated-schema leftovers: after a completed 524 the shadow parent
    -- was renamed to fact_records and the rollback heap was dropped (fresh)
    -- or kept as fact_records_cutover_old (populated); dropping the
    -- partitioned shadow parent also drops its leaves. Every DROP TABLE is
    -- qualified with current_schema() so search_path = '<iso>, public' can
    -- never fall through and reap public's cutover tables.
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_partition_shadow CASCADE', current_schema());
    EXECUTE format('DROP TABLE IF EXISTS %I.fact_records_cutover_old CASCADE', current_schema());

    -- Public path only: the staging and rollback schemas are global and
    -- were only created when 517/524 ran against public.
    IF current_schema() = 'public' THEN
        DROP SCHEMA IF EXISTS eshu_partition_cutover_old CASCADE;
        DROP SCHEMA IF EXISTS eshu_partition_stage CASCADE;
    END IF;
END;
$partition_cutover_cleanup$;
