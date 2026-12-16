-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B Pre-PR4 trigger modernization: replace 088's two
-- transition-table statement triggers on fact_records with one
-- partition-compatible FOR EACH ROW trigger carrying the exact 088
-- legacy-row predicate in its WHEN clause.
--
-- Why: 088's guard_legacy_container_image_identity_statement() scans the
-- statement-level NEW-row transition relation on every fact_records INSERT
-- and UPDATE statement -- including file, vulnerability.suppression, and
-- other non-container-image writes that can never be legacy rows. The row
-- trigger's WHEN clause is evaluated in C before the function is entered,
-- so non-legacy rows never invoke PL/pgSQL at all (and need no extra
-- grant), and no transition relation is ever materialized on this hot
-- table. FOR EACH ROW triggers attach to declarative partitioned parents
-- without a transition-table restriction, so this also clears the path for
-- PR4's PARTITION BY LIST (domain_family) shadow-table cutover.
--
-- Zero-drift notes (verified against 088 lines 372-483):
-- - Legacy predicate is exactly 088's: fact_kind =
--   'reducer_container_image_identity' AND
--   COALESCE(payload->>'identity_format', '') <> 'image_ref_v2'. 088 does
--   NOT filter tombstoned rows, so neither does the WHEN clause: a legacy
--   tombstone still fails closed post-cutover, exactly as under 088 (live
--   oracle probe on PG 18.7: the verbatim 088 function rejects a legacy
--   tombstone with SQLSTATE 55000 once a cutover row exists).
-- - 088 inspects only the NEW transition table on UPDATE (never OLD), so
--   the WHEN clause reads only NEW -- an UPDATE that converts a legacy row
--   to image_ref_v2 passes, exactly as under 088.
-- - DELETE fires neither trigger (088 was AFTER INSERT OR UPDATE only).
-- - Cutover lookup, advisory lock
--   (hashtextextended(scope_id || E'\x1f' || generation_id, 5854)),
--   read-committed isolation check, and the 55000/message are identical to
--   088. The function keeps 088's attributes (SECURITY INVOKER default,
--   VOLATILE) and the schema-qualified cutover lookup via TG_TABLE_SCHEMA.
-- - Pre-cutover multi-generation statements: 088's statement scan rejected
--   a single statement writing legacy rows in two generations even before
--   any cutover; a row trigger cannot see across rows, so this narrow
--   writer-discipline check is retired. Cutover fail-closed behavior is
--   unchanged: any legacy row in a cut over generation still raises 55000.
--
-- Lock profile: the DO block issues only DROP TRIGGER (SHARE ROW
-- EXCLUSIVE on fact_records, catalog-only, bounded by the migrator's
-- lock_timeout and retry); CREATE OR REPLACE FUNCTION/TRIGGER take the
-- same catalog lock. No data is read or written: bulk-DML-free, so #7961's
-- lock-shape gate stays green. Idempotent: every statement is IF EXISTS /
-- OR REPLACE, so the local supervisor's ledger-less re-apply converges.
-- 088 itself is never edited (#7002).
DO $migration$
BEGIN
    DROP TRIGGER IF EXISTS
        fact_records_legacy_container_image_identity_cutover_guard_insert_statement
        ON fact_records;
    DROP TRIGGER IF EXISTS
        fact_records_legacy_container_image_identity_cutover_guard_update_statement
        ON fact_records;
END;
$migration$;

DROP FUNCTION IF EXISTS
    guard_legacy_container_image_identity_statement()
CASCADE;

CREATE OR REPLACE FUNCTION guard_legacy_container_image_identity_row()
RETURNS trigger
LANGUAGE plpgsql
AS $function$
DECLARE
    cutover_exists BOOLEAN;
BEGIN
    IF current_setting('transaction_isolation') NOT IN (
        'read committed',
        'read uncommitted'
    ) THEN
        RAISE EXCEPTION
            'legacy container image identity writes require read committed isolation during image_ref_v2 cutover';
    END IF;
    PERFORM pg_advisory_xact_lock(
        hashtextextended(
            NEW.scope_id || E'\x1f' || NEW.generation_id,
            5854
        )
    );
    EXECUTE format(
        'SELECT EXISTS (
            SELECT 1
            FROM %I.container_image_identity_cutovers AS cutover
            WHERE cutover.scope_id = $1
              AND cutover.generation_id = $2
        )',
        TG_TABLE_SCHEMA
    )
    INTO cutover_exists
    USING NEW.scope_id, NEW.generation_id;
    IF cutover_exists THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'legacy container image identity writer is incompatible with completed image_ref_v2 cutover';
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE TRIGGER fact_records_legacy_container_image_identity_cutover_guard_row
AFTER INSERT OR UPDATE ON fact_records
FOR EACH ROW
WHEN (
    NEW.fact_kind = 'reducer_container_image_identity'
    AND COALESCE(NEW.payload->>'identity_format', '') <> 'image_ref_v2'
)
EXECUTE FUNCTION guard_legacy_container_image_identity_row();
