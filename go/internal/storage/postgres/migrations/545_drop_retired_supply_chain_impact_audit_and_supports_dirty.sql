-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12921 Wave 4: post-rollout destructive cleanup once every deployed pod
-- is >= 919f2a7a38 (after #13104 Wave 2 retired the winners audit sweep
-- and #13107 Wave 3 retired the Gen-1 supports backfill, dirty fence, and
-- readiness gate; no Go readers, writers, or dual-writes remain for the
-- objects dropped here).
--
-- Pure DDL (zero bulk DML, #7961): every drop is schema-qualified via
-- current_schema() and catalog-guarded so isolated schemas never resolve
-- through search_path into public and re-apply takes zero locks on hot
-- tables.
--
-- Dropped, in order:
--   1. The two dead fact_records dirty-scope row triggers from migration
--      338 (supply_chain_impact_finding_supports_dirty_insert,
--      supply_chain_impact_finding_supports_dirty_update). Migration 524
--      partitioned fact_records, so the parent's triggers are cloned onto
--      every leaf partition; this migration probes pg_trigger on the
--      parent and on every partition listed in pg_inherits and drops each
--      copy it finds (dropping the parent copy also drops its clones, and
--      the per-partition DROP TRIGGER IF EXISTS stays a no-op in that
--      case). Only parent-level triggers (tgparentid = 0) are probed and
--      the parent drops first, so a cloned partition trigger is never
--      dropped before its parent (SQLSTATE 2BP01); a stray trigger created
--      directly on a partition still drops after the parent.
--   2. Trigger function supply_chain_impact_finding_supports_mark_dirty()
--      (338, re-hardened by 523b), orphaned once its triggers are gone.
--   3. Table supply_chain_impact_finding_supports_dirty (338), the
--      old-writer fence orphaned by #13107 / Wave 3.
--   4. Table supply_chain_impact_winners_audit_sweep (335), the staged
--      winners audit sweep cursor orphaned by #13104 / Wave 2.
--
-- Preserved intentionally:
--   - supply_chain_impact_finding_supports_backfill (338): kept for the
--     #12366 KEV fill and the Stage 2B-1 owner-scope v2 markers that share
--     the marker table; it is not part of the retired Gen-1 fence.
--   - All other fact_records triggers (permanent write-stops 092, 358,
--     513, and the 139/143 package-manifest dirty marks) stay intact.

DO $migration$
DECLARE
    v_schema TEXT := current_schema();
    v_parent REGCLASS;
    v_rec    RECORD;
    v_fn     TEXT;
BEGIN
    v_parent := to_regclass(format('%I.fact_records', v_schema));
    IF v_parent IS NOT NULL THEN
        FOR v_rec IN
            SELECT c.relname AS relname, t.tgname::text AS tgname
            FROM pg_trigger AS t
            JOIN pg_class AS c ON c.oid = t.tgrelid
            JOIN pg_namespace AS n ON n.oid = c.relnamespace
            WHERE n.nspname = v_schema
              AND NOT t.tgisinternal
              AND t.tgparentid = 0
              AND t.tgname IN (
                  'supply_chain_impact_finding_supports_dirty_insert',
                  'supply_chain_impact_finding_supports_dirty_update'
              )
              AND (
                  t.tgrelid = v_parent
                  OR t.tgrelid IN (
                      SELECT inhrelid FROM pg_inherits WHERE inhparent = v_parent
                  )
              )
            ORDER BY (t.tgrelid = v_parent) DESC, c.relname, t.tgname
        LOOP
            EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I.%I', v_rec.tgname, v_schema, v_rec.relname);
        END LOOP;
    END IF;

    FOREACH v_fn IN ARRAY ARRAY[
        'supply_chain_impact_finding_supports_mark_dirty'
    ] LOOP
        IF to_regprocedure(format('%I.%I()', v_schema, v_fn)) IS NOT NULL THEN
            EXECUTE format('DROP FUNCTION IF EXISTS %I.%I()', v_schema, v_fn);
        END IF;
    END LOOP;

    IF to_regclass(format('%I.supply_chain_impact_finding_supports_dirty', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.supply_chain_impact_finding_supports_dirty', v_schema);
    END IF;

    IF to_regclass(format('%I.supply_chain_impact_winners_audit_sweep', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.supply_chain_impact_winners_audit_sweep', v_schema);
    END IF;
END;
$migration$;
