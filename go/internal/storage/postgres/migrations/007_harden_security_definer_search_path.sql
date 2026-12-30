-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Restore the pinned search_path of the twelve functions the v1.0 squash
-- left unpinned (#13647). Before the squash, every one of them ran
-- set_config('search_path', 'pg_catalog, <schema>, pg_temp', true) and then
-- ALTER FUNCTION ... SET search_path FROM CURRENT, so the captured value put
-- pg_catalog first and pg_temp last. The squash kept the FROM CURRENT lines
-- in 001 but dropped the set_config, so each function captured whatever
-- session search_path applied 001 ("public", or "<schema>,public" in an
-- isolated test schema). With pg_temp implicitly searched first, a caller's
-- temporary table can then shadow the tables the nine SECURITY DEFINER
-- triggers write and run them with the owner's privileges.
--
-- 001 is immutable (#7002), so this forward migration re-pins each function
-- that exists in current_schema() to pg_catalog, current_schema(), pg_temp.
-- It touches only pg_proc.proconfig, holds no table locks, and is
-- idempotent: a re-run writes the same value. A function absent from
-- current_schema() is skipped, so the file applies cleanly in public and in
-- any isolated schema.
DO $migration$
DECLARE
    v_schema text := current_schema();
    v_signature text;
    v_function regprocedure;
BEGIN
    FOREACH v_signature IN ARRAY ARRAY[
        'advisory_catalog_capture_generation_change()',
        'advisory_catalog_capture_scope_change()',
        'advisory_catalog_generation_has_facts(text, text)',
        'advisory_catalog_scope_has_rollup_keys(text)',
        'changed_since_cleanup_deleted_scopes()',
        'domain_readiness_gate_bits(text, text, text, text, text, text)',
        'domain_readiness_gates_on_phase_delete()',
        'domain_readiness_gates_on_phase_insert()',
        'domain_readiness_gates_on_phase_update()',
        'generation_retention_row_count_cache_cleanup()',
        'supply_chain_impact_winners_capture_activation()',
        'supply_chain_impact_winners_capture_scope_delete()'
    ]
    LOOP
        v_function := to_regprocedure(format('%I.%s', v_schema, v_signature));
        IF v_function IS NULL THEN
            CONTINUE;
        END IF;
        EXECUTE format(
            'ALTER FUNCTION %s SET search_path = pg_catalog, %I, pg_temp',
            v_function, v_schema
        );
    END LOOP;
END
$migration$;
