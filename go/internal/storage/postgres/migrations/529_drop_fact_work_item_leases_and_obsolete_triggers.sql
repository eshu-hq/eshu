-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12918 PR 3 (Stage 5 of Epic #11935): post-rollout destructive cleanup once
-- every deployed pod is >= 90ba976df3 (no Go dual-writes or readers of
-- fact_work_item_leases, and no pre-088 / pre-096 / pre-358 rolling-upgrade
-- writers remain).
--
-- Pure DDL (zero bulk DML, #7961): every drop is schema-qualified via
-- current_schema() and catalog-guarded so isolated schemas never resolve
-- through search_path into public and re-apply takes zero locks on hot tables.
--
-- Dropped:
--   1. Table fact_work_item_leases (migrations 322-326; Go dual-writes and
--      orphan observer retired in #12918 PR 2).
--   2. Obsolete rolling-upgrade triggers on fact_work_items (4 triggers,
--      3 functions):
--      - 088: fact_work_items_container_image_identity_claim_epoch_advance
--        + advance_container_image_identity_claim_epoch() (ClaimBatch
--        explicitly advances container_image_identity_claim_epoch on claim).
--      - 096: fact_work_items_require_provenance_edge_identity_insert,
--        fact_work_items_require_provenance_edge_identity_update,
--        fact_work_items_enforce_provenance_edge_identity_upgrade
--        + require_provenance_edge_identity_upgrade(),
--        enforce_provenance_edge_identity_upgrade().
--   3. Obsolete rolling-upgrade triggers on fact_records (2 live triggers +
--      2 idempotent 088 statement-trigger drops, 2 functions):
--      - 338: supply_chain_impact_finding_supports_dirty_insert,
--        supply_chain_impact_finding_supports_dirty_update
--        + supply_chain_impact_finding_supports_mark_dirty() (unreachable
--        behind 358's unconditional BEFORE write-stop trigger post-524).
--      - 088's replaced statement triggers (idempotent drop using ::name for
--        PostgreSQL's 63-byte NAMEDATALEN truncation):
--        fact_records_legacy_container_image_identity_cutover_guard_insert_statement,
--        fact_records_legacy_container_image_identity_cutover_guard_update_statement
--        + guard_legacy_container_image_identity_statement().
--
-- Preserved intentionally:
--   - fact_records_legacy_container_image_identity_cutover_guard_row (513):
--     permanent write-stop rejecting legacy v1 container_image_identity writes
--     once a scope holds a container_image_identity_cutovers marker (exercised
--     by internal/reducer/containerimage live cutover & cache proofs).
--   - fact_records_reject_container_image_identity_v2 (092): permanent
--     write-stop on fact_records for digest_v3 scopes.
--   - fact_records_reject_supply_chain_impact_finding (358): permanent
--     write-stop on fact_records for supply_chain_impact findings.
--   - ingestion_scopes_container_image_identity_state_reset (092): live
--     runtime trigger advancing container_image_identity_scope_state
--     activation_epoch on active_generation_id changes.
--   - container_image_identity_cutover_marker_guard (088/092): cold-table
--     BEFORE INSERT guard on container_image_identity_cutovers (zero hot-path
--     writes; table kept).
--   - All five container_image_identity_* columns on fact_work_items: live
--     fencing/authorization contract for PostgresContainerImageIdentitySupportWriter
--     and ReducerQueue Ack/Fail/Retry plus v2/v3 status CHECK constraints.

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
            'supply_chain_impact_finding_supports_dirty_insert',
            'supply_chain_impact_finding_supports_dirty_update',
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
        'supply_chain_impact_finding_supports_mark_dirty',
        'guard_legacy_container_image_identity_statement'
    ] LOOP
        IF to_regprocedure(format('%I.%I()', v_schema, v_fn)) IS NOT NULL THEN
            EXECUTE format('DROP FUNCTION IF EXISTS %I.%I()', v_schema, v_fn);
        END IF;
    END LOOP;
END;
$migration$;
