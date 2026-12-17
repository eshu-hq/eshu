-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12940: let the #11944 Stage 2B PR2b online domain_family backfill update
-- historical fact_records rows without tripping the row trigger functions on
-- fact_records that reject the write or mark a read model dirty.
--
-- Why: the backfill (backfill/domain/family, updateCTIDBatchSQL) only runs
-- SET domain_family = <resolved family> on rows WHERE domain_family IS NULL.
-- Those rows predate 506, and the triggers fire on any UPDATE whose NEW
-- (or OLD) fact_kind matches:
--   - 358 reject_supply_chain_impact_finding_fact_record_write() raises for
--     every reducer_supply_chain_impact_finding row.
--   - 092 reject_container_image_identity_fact_record_write() raises for a
--     reducer_container_image_identity row in a digest_v3-capable scope.
--   - 513 guard_legacy_container_image_identity_row() raises for a legacy
--     reducer_container_image_identity row in a cut over generation, after a
--     read-committed check and a per-generation advisory lock.
-- The first batch holding one of those rows fails with SQLSTATE 55000 and
-- the sweep stalls at that ctid for good. Letting it through must not
-- trip the two AFTER UPDATE dirty marks either:
--   - 338 supply_chain_impact_finding_supports_mark_dirty() marks the scope
--     of every reducer_supply_chain_impact_finding row a writer without the
--     supports maintainer updates. A non-empty dirty table fails the
--     supports readers closed, and the drain re-derives the scope from
--     fact_records.
--   - 139 package_manifest_consumption_keys_mark_dirty() (143's triggers)
--     marks the scope of every dependency Variable content_entity and
--     package_registry.package row it sees updated, which fences the
--     package manifest read model until a rebuild.
-- A NULL -> family fill changes no content either mark tracks.
--
-- Change: each function keeps its shipped body unchanged, with one guard
-- added as the first statement. The guard returns at once (NEW from the
-- three BEFORE functions, NULL from the two AFTER functions, so no mark is
-- written) only when all hold:
--   - TG_OP = 'UPDATE',
--   - OLD.domain_family IS NULL AND NEW.domain_family IS NOT NULL,
--   - each of the other 17 fact_records columns (003 + 506 + 515; 517's
--     shadow DDL lists the same 18) IS NOT DISTINCT FROM its OLD value.
-- Any INSERT, DELETE, any UPDATE that changes another column, and any
-- UPDATE of a row whose OLD.domain_family is already set runs the shipped
-- body: the same raise (ERRCODE, MESSAGE, and for 358 the CONSTRAINT and
-- TABLE diagnostics the reducer classifier reads) or the same dirty mark.
-- No setting is read: the row shape alone decides. This narrows 358's
-- "unconditional" stop to writes that change fact content, which is what
-- the stop exists to refuse, and fact_records_domain_family_matches_kind_chk
-- (512) still requires the filled value to equal fact_domain_family(fact_kind).
-- In 513's function the guard runs before the isolation check and the
-- advisory lock, so a backfill batch takes neither. 517b's delta capture
-- trigger is left alone: it must record backfill updates for the shadow.
--
-- After 524 fact_records is LIST-partitioned on domain_family NOT NULL, so
-- OLD.domain_family IS NULL cannot hold and the guard never passes: every
-- post-cutover write keeps the exact shipped behavior.
--
-- Order: 523b sorts after 523 and before 524 (as 517b sits between 517 and
-- 518) and is not deferred, so a mid-backfill database applies it in the
-- same bootstrap run whose 524 then refuses (shadow absent while 517
-- defers). A file after 524 would never apply there. /readyz still keys on
-- 524's receipt.
--
-- Lock profile: CREATE OR REPLACE FUNCTION, ALTER FUNCTION ... SET, REVOKE,
-- and set_config only. They rewrite pg_proc rows; no CREATE/DROP TRIGGER, no
-- ALTER TABLE, no lock on fact_records, no row read or written. The triggers
-- keep pointing at the same function OIDs, so this works on the pre-524 heap
-- and the post-524 partitioned parent alike, and a re-apply is a no-op.
-- Function attributes stay as shipped: the three stop-write functions and
-- 139's are SECURITY INVOKER, VOLATILE, with no search_path pin (092's
-- lookups still resolve through the caller's search_path and 513's still use
-- TG_TABLE_SCHEMA); 338's stays SECURITY DEFINER with its pinned search_path
-- and no PUBLIC EXECUTE. 092, 139, 338, 358, and 513 are never edited
-- (#7002).

CREATE OR REPLACE FUNCTION reject_supply_chain_impact_finding_fact_record_write()
RETURNS trigger
LANGUAGE plpgsql
AS $function$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.domain_family IS NULL
            AND NEW.domain_family IS NOT NULL
            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id
            AND NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id
            AND NEW.generation_id IS NOT DISTINCT FROM OLD.generation_id
            AND NEW.fact_kind IS NOT DISTINCT FROM OLD.fact_kind
            AND NEW.stable_fact_key IS NOT DISTINCT FROM OLD.stable_fact_key
            AND NEW.schema_version IS NOT DISTINCT FROM OLD.schema_version
            AND NEW.collector_kind IS NOT DISTINCT FROM OLD.collector_kind
            AND NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token
            AND NEW.source_confidence IS NOT DISTINCT FROM OLD.source_confidence
            AND NEW.source_system IS NOT DISTINCT FROM OLD.source_system
            AND NEW.source_fact_key IS NOT DISTINCT FROM OLD.source_fact_key
            AND NEW.source_uri IS NOT DISTINCT FROM OLD.source_uri
            AND NEW.source_record_id IS NOT DISTINCT FROM OLD.source_record_id
            AND NEW.observed_at IS NOT DISTINCT FROM OLD.observed_at
            AND NEW.ingested_at IS NOT DISTINCT FROM OLD.ingested_at
            AND NEW.is_tombstone IS NOT DISTINCT FROM OLD.is_tombstone
            AND NEW.payload IS NOT DISTINCT FROM OLD.payload
        THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION USING
        ERRCODE = '55000',
        MESSAGE = 'reducer_supply_chain_impact_finding fact_records writes are stopped: findings are stored in supply_chain_impact_finding_supports (#10880)',
        CONSTRAINT = 'fact_records_reject_supply_chain_impact_finding',
        TABLE = 'fact_records';
END;
$function$;

CREATE OR REPLACE FUNCTION reject_container_image_identity_fact_record_write()
RETURNS trigger
LANGUAGE plpgsql
AS $function$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.domain_family IS NULL
            AND NEW.domain_family IS NOT NULL
            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id
            AND NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id
            AND NEW.generation_id IS NOT DISTINCT FROM OLD.generation_id
            AND NEW.fact_kind IS NOT DISTINCT FROM OLD.fact_kind
            AND NEW.stable_fact_key IS NOT DISTINCT FROM OLD.stable_fact_key
            AND NEW.schema_version IS NOT DISTINCT FROM OLD.schema_version
            AND NEW.collector_kind IS NOT DISTINCT FROM OLD.collector_kind
            AND NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token
            AND NEW.source_confidence IS NOT DISTINCT FROM OLD.source_confidence
            AND NEW.source_system IS NOT DISTINCT FROM OLD.source_system
            AND NEW.source_fact_key IS NOT DISTINCT FROM OLD.source_fact_key
            AND NEW.source_uri IS NOT DISTINCT FROM OLD.source_uri
            AND NEW.source_record_id IS NOT DISTINCT FROM OLD.source_record_id
            AND NEW.observed_at IS NOT DISTINCT FROM OLD.observed_at
            AND NEW.ingested_at IS NOT DISTINCT FROM OLD.ingested_at
            AND NEW.is_tombstone IS NOT DISTINCT FROM OLD.is_tombstone
            AND NEW.payload IS NOT DISTINCT FROM OLD.payload
        THEN
            RETURN NEW;
        END IF;
    END IF;
    IF EXISTS (
        SELECT 1
        FROM container_image_identity_scope_state AS state
        WHERE state.scope_id = NEW.scope_id
          AND state.active_set_id IS NOT NULL
    ) OR EXISTS (
        SELECT 1
        FROM fact_work_items AS work_item
        WHERE work_item.work_item_id = NEW.source_fact_key
          AND work_item.scope_id = NEW.scope_id
          AND work_item.generation_id = NEW.generation_id
          AND work_item.stage = 'reducer'
          AND work_item.domain = 'container_image_identity'
          AND work_item.container_image_identity_v3_required
    ) THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'reducer_container_image_identity fact_records writes are disabled for a digest_v3-capable scope';
    END IF;
    RETURN NEW;
END;
$function$;

CREATE OR REPLACE FUNCTION guard_legacy_container_image_identity_row()
RETURNS trigger
LANGUAGE plpgsql
AS $function$
DECLARE
    cutover_exists BOOLEAN;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.domain_family IS NULL
            AND NEW.domain_family IS NOT NULL
            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id
            AND NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id
            AND NEW.generation_id IS NOT DISTINCT FROM OLD.generation_id
            AND NEW.fact_kind IS NOT DISTINCT FROM OLD.fact_kind
            AND NEW.stable_fact_key IS NOT DISTINCT FROM OLD.stable_fact_key
            AND NEW.schema_version IS NOT DISTINCT FROM OLD.schema_version
            AND NEW.collector_kind IS NOT DISTINCT FROM OLD.collector_kind
            AND NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token
            AND NEW.source_confidence IS NOT DISTINCT FROM OLD.source_confidence
            AND NEW.source_system IS NOT DISTINCT FROM OLD.source_system
            AND NEW.source_fact_key IS NOT DISTINCT FROM OLD.source_fact_key
            AND NEW.source_uri IS NOT DISTINCT FROM OLD.source_uri
            AND NEW.source_record_id IS NOT DISTINCT FROM OLD.source_record_id
            AND NEW.observed_at IS NOT DISTINCT FROM OLD.observed_at
            AND NEW.ingested_at IS NOT DISTINCT FROM OLD.ingested_at
            AND NEW.is_tombstone IS NOT DISTINCT FROM OLD.is_tombstone
            AND NEW.payload IS NOT DISTINCT FROM OLD.payload
        THEN
            RETURN NEW;
        END IF;
    END IF;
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

-- 338's old-writer fence, replaced in 338's exact hardening order: CREATE OR
-- REPLACE keeps the owner and the ACL but resets SECURITY DEFINER and the
-- pinned search_path to what the statement says, so the function is created
-- SECURITY DEFINER under the caller's search_path (it must land in this
-- schema), then its search_path is pinned to pg_catalog, this schema, and
-- pg_temp last with ALTER FUNCTION ... SET search_path FROM CURRENT, PUBLIC
-- EXECUTE is revoked again, and the caller's search_path is restored.
SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);
CREATE OR REPLACE FUNCTION supply_chain_impact_finding_supports_mark_dirty()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.domain_family IS NULL
            AND NEW.domain_family IS NOT NULL
            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id
            AND NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id
            AND NEW.generation_id IS NOT DISTINCT FROM OLD.generation_id
            AND NEW.fact_kind IS NOT DISTINCT FROM OLD.fact_kind
            AND NEW.stable_fact_key IS NOT DISTINCT FROM OLD.stable_fact_key
            AND NEW.schema_version IS NOT DISTINCT FROM OLD.schema_version
            AND NEW.collector_kind IS NOT DISTINCT FROM OLD.collector_kind
            AND NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token
            AND NEW.source_confidence IS NOT DISTINCT FROM OLD.source_confidence
            AND NEW.source_system IS NOT DISTINCT FROM OLD.source_system
            AND NEW.source_fact_key IS NOT DISTINCT FROM OLD.source_fact_key
            AND NEW.source_uri IS NOT DISTINCT FROM OLD.source_uri
            AND NEW.source_record_id IS NOT DISTINCT FROM OLD.source_record_id
            AND NEW.observed_at IS NOT DISTINCT FROM OLD.observed_at
            AND NEW.ingested_at IS NOT DISTINCT FROM OLD.ingested_at
            AND NEW.is_tombstone IS NOT DISTINCT FROM OLD.is_tombstone
            AND NEW.payload IS NOT DISTINCT FROM OLD.payload
        THEN
            RETURN NULL;
        END IF;
    END IF;
    INSERT INTO supply_chain_impact_finding_supports_dirty AS dirty (scope_id)
    VALUES (NEW.scope_id)
    ON CONFLICT (scope_id) DO UPDATE
    SET dirty_version = dirty.dirty_version + 1, marked_at = now();
    RETURN NULL;
END
$function$;
SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION supply_chain_impact_finding_supports_mark_dirty() SET search_path FROM CURRENT;
REVOKE ALL ON FUNCTION supply_chain_impact_finding_supports_mark_dirty() FROM PUBLIC;
SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);

-- 139's package manifest fence keeps 139's shipped attributes: SECURITY
-- INVOKER, no pinned search_path, and the default EXECUTE grant (CREATE OR
-- REPLACE keeps the ACL; 143 only re-created its triggers).
CREATE OR REPLACE FUNCTION package_manifest_consumption_keys_mark_dirty()
RETURNS trigger
LANGUAGE plpgsql
AS $function$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.domain_family IS NULL
            AND NEW.domain_family IS NOT NULL
            AND NEW.fact_id IS NOT DISTINCT FROM OLD.fact_id
            AND NEW.scope_id IS NOT DISTINCT FROM OLD.scope_id
            AND NEW.generation_id IS NOT DISTINCT FROM OLD.generation_id
            AND NEW.fact_kind IS NOT DISTINCT FROM OLD.fact_kind
            AND NEW.stable_fact_key IS NOT DISTINCT FROM OLD.stable_fact_key
            AND NEW.schema_version IS NOT DISTINCT FROM OLD.schema_version
            AND NEW.collector_kind IS NOT DISTINCT FROM OLD.collector_kind
            AND NEW.fencing_token IS NOT DISTINCT FROM OLD.fencing_token
            AND NEW.source_confidence IS NOT DISTINCT FROM OLD.source_confidence
            AND NEW.source_system IS NOT DISTINCT FROM OLD.source_system
            AND NEW.source_fact_key IS NOT DISTINCT FROM OLD.source_fact_key
            AND NEW.source_uri IS NOT DISTINCT FROM OLD.source_uri
            AND NEW.source_record_id IS NOT DISTINCT FROM OLD.source_record_id
            AND NEW.observed_at IS NOT DISTINCT FROM OLD.observed_at
            AND NEW.ingested_at IS NOT DISTINCT FROM OLD.ingested_at
            AND NEW.is_tombstone IS NOT DISTINCT FROM OLD.is_tombstone
            AND NEW.payload IS NOT DISTINCT FROM OLD.payload
        THEN
            RETURN NULL;
        END IF;
    END IF;
    IF current_setting('eshu.package_manifest_consumption_keys_writer', true) = 'sidecar' THEN
        RETURN NULL;
    END IF;

    IF TG_OP = 'UPDATE' THEN
        INSERT INTO package_manifest_consumption_key_dirty_scopes (scope_id)
        SELECT DISTINCT scope_id
        FROM (VALUES (OLD.scope_id), (NEW.scope_id)) AS changed(scope_id)
        ON CONFLICT (scope_id) DO UPDATE SET marked_at = EXCLUDED.marked_at;
    ELSIF TG_OP = 'DELETE' THEN
        INSERT INTO package_manifest_consumption_key_dirty_scopes (scope_id)
        VALUES (OLD.scope_id)
        ON CONFLICT (scope_id) DO UPDATE SET marked_at = EXCLUDED.marked_at;
    ELSE
        INSERT INTO package_manifest_consumption_key_dirty_scopes (scope_id)
        VALUES (NEW.scope_id)
        ON CONFLICT (scope_id) DO UPDATE SET marked_at = EXCLUDED.marked_at;
    END IF;
    RETURN NULL;
END
$function$;
