-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12104: widen advisory_catalog_rollup dirty-scope capture so membership is
-- keyed on fact kind and existing rollup membership, not only
-- scope_kind = 'vulnerability_intelligence'.
--
-- Migration 375's capture functions ignored any scope whose scope_kind was not
-- 'vulnerability_intelligence' (for example, an extension host defaulting to
-- 'component'), even though ListCatalogQuery and advisory_catalog_rollup
-- include any active scope carrying vulnerability.cve,
-- vulnerability.affected_package, or vulnerability.known_exploited facts.
--
-- Both SECURITY DEFINER trigger functions keep their existing trigger
-- definitions (ingestion_scopes_advisory_catalog_dirty_capture and
-- scope_generations_advisory_catalog_dirty_capture) and short-circuit on the
-- canonical scope_kind fast path with zero table probes. Non-canonical scopes
-- share two single-statement PL/pgSQL probe helpers so every trigger arm
-- shares one cached generic SPI plan per session (warming in <= 2 Acks instead
-- of re-planning per trigger arm) and stays on index-only scans with zero row
-- locks across advisory_catalog_rollup_scope_keys_pkey and the three per-kind
-- active partial indexes on fact_records.

SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE OR REPLACE FUNCTION advisory_catalog_scope_has_rollup_keys(p_scope_id TEXT)
RETURNS BOOLEAN LANGUAGE plpgsql STABLE AS $function$
BEGIN
    PERFORM 1
    FROM advisory_catalog_rollup_scope_keys AS sk
    WHERE sk.scope_id = p_scope_id
    ORDER BY sk.advisory_key ASC
    LIMIT 1;
    RETURN FOUND;
END;
$function$;

CREATE OR REPLACE FUNCTION advisory_catalog_generation_has_facts(
    p_scope_id TEXT,
    p_generation_id TEXT
) RETURNS BOOLEAN LANGUAGE plpgsql STABLE AS $function$
BEGIN
    IF p_generation_id IS NULL THEN
        RETURN FALSE;
    END IF;
    RETURN EXISTS (
        SELECT 1
        FROM (
            SELECT 1
            FROM fact_records AS f
            WHERE f.scope_id = p_scope_id
              AND f.generation_id = p_generation_id
              AND f.fact_kind = 'vulnerability.cve'
              AND f.is_tombstone = FALSE
            ORDER BY f.fact_id ASC
            LIMIT 1
        ) AS cve_hit
    ) OR EXISTS (
        SELECT 1
        FROM (
            SELECT 1
            FROM fact_records AS f
            WHERE f.scope_id = p_scope_id
              AND f.generation_id = p_generation_id
              AND f.fact_kind = 'vulnerability.affected_package'
              AND f.is_tombstone = FALSE
            ORDER BY f.fact_id ASC
            LIMIT 1
        ) AS pkg_hit
    ) OR EXISTS (
        SELECT 1
        FROM (
            SELECT 1
            FROM fact_records AS f
            WHERE f.scope_id = p_scope_id
              AND f.generation_id = p_generation_id
              AND f.fact_kind = 'vulnerability.known_exploited'
              AND f.is_tombstone = FALSE
            ORDER BY f.fact_id ASC
            LIMIT 1
        ) AS kev_hit
    );
END;
$function$;

CREATE OR REPLACE FUNCTION advisory_catalog_capture_scope_change()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $function$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.active_generation_id IS NULL THEN
            RETURN NEW;
        END IF;
        IF NEW.scope_kind = 'vulnerability_intelligence'
           OR advisory_catalog_scope_has_rollup_keys(NEW.scope_id)
           OR advisory_catalog_generation_has_facts(NEW.scope_id, NEW.active_generation_id) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.active_generation_id, NULL);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        IF NEW.active_generation_id IS NOT DISTINCT FROM OLD.active_generation_id THEN
            RETURN NEW;
        END IF;
        IF NEW.scope_kind = 'vulnerability_intelligence'
           OR OLD.scope_kind = 'vulnerability_intelligence'
           OR advisory_catalog_scope_has_rollup_keys(NEW.scope_id)
           OR advisory_catalog_generation_has_facts(NEW.scope_id, NEW.active_generation_id)
           OR advisory_catalog_generation_has_facts(OLD.scope_id, OLD.active_generation_id) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.active_generation_id, OLD.active_generation_id);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.scope_kind = 'vulnerability_intelligence'
           OR advisory_catalog_scope_has_rollup_keys(OLD.scope_id)
           OR advisory_catalog_generation_has_facts(OLD.scope_id, OLD.active_generation_id) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (OLD.scope_id, NULL, OLD.active_generation_id);
        END IF;
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$function$;

CREATE OR REPLACE FUNCTION advisory_catalog_capture_generation_change()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $function$
DECLARE
    v_scope_id TEXT;
    v_generation_id TEXT;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'active' THEN
            RETURN NEW;
        END IF;
        v_scope_id := NEW.scope_id;
        v_generation_id := NEW.generation_id;
    ELSIF TG_OP = 'UPDATE' THEN
        IF NEW.status IS NOT DISTINCT FROM OLD.status THEN
            RETURN NEW;
        END IF;
        IF NEW.status <> 'active' AND OLD.status <> 'active' THEN
            RETURN NEW;
        END IF;
        v_scope_id := NEW.scope_id;
        v_generation_id := NEW.generation_id;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.status <> 'active' THEN
            RETURN OLD;
        END IF;
        v_scope_id := OLD.scope_id;
        v_generation_id := OLD.generation_id;
    ELSE
        RETURN NULL;
    END IF;

    IF EXISTS (
        SELECT 1
        FROM ingestion_scopes AS s
        WHERE s.scope_id = v_scope_id
          AND s.scope_kind = 'vulnerability_intelligence'
    ) OR advisory_catalog_scope_has_rollup_keys(v_scope_id)
      OR advisory_catalog_generation_has_facts(v_scope_id, v_generation_id) THEN
        INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
        VALUES (v_scope_id, v_generation_id, NULL);
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$function$;

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION advisory_catalog_scope_has_rollup_keys(TEXT) SET search_path FROM CURRENT;
ALTER FUNCTION advisory_catalog_scope_has_rollup_keys(TEXT) SET plan_cache_mode = force_generic_plan;
ALTER FUNCTION advisory_catalog_generation_has_facts(TEXT, TEXT) SET search_path FROM CURRENT;
ALTER FUNCTION advisory_catalog_generation_has_facts(TEXT, TEXT) SET plan_cache_mode = force_generic_plan;
ALTER FUNCTION advisory_catalog_capture_scope_change() SET search_path FROM CURRENT;
ALTER FUNCTION advisory_catalog_capture_generation_change() SET search_path FROM CURRENT;

REVOKE ALL ON FUNCTION advisory_catalog_scope_has_rollup_keys(TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_generation_has_facts(TEXT, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_capture_scope_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_capture_generation_change() FROM PUBLIC;

SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
