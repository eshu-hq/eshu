-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR4a (part 2): attach the delta-capture row trigger that
-- fires 517's SECURITY DEFINER fact_records_capture_partition_delta() on
-- live fact_records, keeping the shadow current while the Go backfill
-- copies.
--
-- This file is pure DDL (zero bulk DML, #7961): one guarded CREATE TRIGGER
-- in one DO block. It splits from 517 the way 516 split from 515: the
-- lock-shape gate reads migration-time EXECUTE of DML text (517's static
-- schema binding) plus locking CREATE TRIGGER as lock-through-DML in one
-- file, so the function and the trigger ship separately.
--
-- Post-cutover idempotency: the block returns at once when live
-- fact_records already has relkind = 'p', so re-applying this file after
-- 518's swap is a clean no-op.
--
-- Lock profile: one CREATE TRIGGER on fact_records on first apply only
-- (SHARE ROW EXCLUSIVE, catalog-only, bounded by the migrator's
-- lock_timeout and retry, the same shape as 513). Pre-cutover re-apply
-- probes pg_trigger first and takes zero lock when the trigger already
-- exists (Wave 25B P2 #12). No heap scan, no rewrite, no CONCURRENTLY.

DO $partition_delta_trigger$
BEGIN
    IF (SELECT relkind FROM pg_class WHERE oid = 'fact_records'::regclass) = 'p' THEN
        RETURN;
    END IF;
    -- Guarded CREATE (Wave 25B P2 #12): pre-cutover re-apply probes
    -- pg_trigger first, so it takes zero lock on live fact_records when
    -- the trigger already exists.
    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'fact_records'::regclass
          AND tgname = 'fact_records_partition_delta_capture_trg'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER fact_records_partition_delta_capture_trg
        AFTER INSERT OR UPDATE OR DELETE ON fact_records
        FOR EACH ROW
        EXECUTE FUNCTION fact_records_capture_partition_delta();
    END IF;
END;
$partition_delta_trigger$;
