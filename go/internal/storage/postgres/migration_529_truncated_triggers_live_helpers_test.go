// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// migration529SQL is the frozen pre-squash 529 drop block, replayed
// verbatim below (Wave 2A folded 529 into 001_baseline.sql, whose
// full-catalog form cannot apply to the truncated-trigger subtest's
// minimal fact_records fixture: its statements reference columns the
// fixture deliberately omits). Every drop is schema-qualified via
// current_schema() and catalog-guarded; statement-trigger names use
// ::name for PostgreSQL's 63-byte NAMEDATALEN truncation.
const migration529SQL = `
DO $migration$
DECLARE
    v_schema TEXT := current_schema();
    v_rel    REGCLASS;
    v_trg    TEXT;
    v_fn     TEXT;
BEGIN
    IF to_regclass(format('%I.fact_work_item_leases', v_schema)) IS NOT NULL THEN
        EXECUTE format('DROP TABLE IF EXISTS %I.fact_work_item_leases', v_schema);
    END IF;

    v_rel := to_regclass(format('%I.fact_work_items', v_schema));
    IF v_rel IS NOT NULL THEN
        FOREACH v_trg IN ARRAY ARRAY[
            'fact_work_items_container_image_identity_claim_epoch_advance',
            'fact_work_items_require_provenance_edge_identity_insert',
            'fact_work_items_require_provenance_edge_identity_update',
            'fact_work_items_enforce_provenance_edge_identity_upgrade'
        ] LOOP
            IF EXISTS (
                SELECT 1
                FROM pg_trigger
                WHERE tgrelid = v_rel
                  AND tgname = v_trg::name
                  AND NOT tgisinternal
            ) THEN
                EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I.fact_work_items', v_trg, v_schema);
            END IF;
        END LOOP;
    END IF;

    v_rel := to_regclass(format('%I.fact_records', v_schema));
    IF v_rel IS NOT NULL THEN
        FOREACH v_trg IN ARRAY ARRAY[
            'fact_records_legacy_container_image_identity_cutover_guard_insert_statement',
            'fact_records_legacy_container_image_identity_cutover_guard_update_statement'
        ] LOOP
            IF EXISTS (
                SELECT 1
                FROM pg_trigger
                WHERE tgrelid = v_rel
                  AND tgname = v_trg::name
                  AND NOT tgisinternal
            ) THEN
                EXECUTE format('DROP TRIGGER IF EXISTS %I ON %I.fact_records', v_trg, v_schema);
            END IF;
        END LOOP;
    END IF;

    FOREACH v_fn IN ARRAY ARRAY[
        'advance_container_image_identity_claim_epoch',
        'require_provenance_edge_identity_upgrade',
        'enforce_provenance_edge_identity_upgrade',
        'guard_legacy_container_image_identity_statement'
    ] LOOP
        IF to_regprocedure(format('%I.%I()', v_schema, v_fn)) IS NOT NULL THEN
            EXECUTE format('DROP FUNCTION IF EXISTS %I.%I()', v_schema, v_fn);
        END IF;
    END LOOP;
END;
$migration$;
`
