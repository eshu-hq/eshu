-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11492: precomputed advisory catalog read model (advisory_catalog_rollup)
-- maintained incrementally by the reducer advisory catalog rollup maintainer.
--
-- The live catalog query (ListCatalogQuery) aggregates every active
-- vulnerability.cve, vulnerability.affected_package, and
-- vulnerability.known_exploited fact across the entire corpus on every
-- unfiltered browse. At repo/advisory scale that full-corpus aggregation
-- exceeds the API read budget. These tables store the exact grouped catalog
-- rows plus a normalized package/purl prefix index, a reverse scope-to-key
-- index for safe deletions and scope retirements, a singleton state/cursor
-- row, and an append-only dirty-scope queue populated by lightweight triggers
-- on ingestion_scopes and scope_generations (zero trigger on fact_records).
--
-- Invalidation contract: vulnerability-intelligence producers publish immutable
-- generations and rotate ingestion_scopes.active_generation_id (or transition
-- scope_generations.status) on every update, which fires the dirty-capture
-- triggers without imposing per-row trigger write amplification on
-- fact_records. Any out-of-band same-generation in-place fact payload overwrite
-- that does not rotate active_generation_id or status is bounded by the
-- reducer maintainer's periodic 6-hour full resweep (RunFullSweep).
--
-- DDL-only (#7961): the reducer creates the singleton state row on first write
-- via INSERT ... ON CONFLICT DO NOTHING.

CREATE TABLE IF NOT EXISTS advisory_catalog_rollup (
    advisory_key TEXT PRIMARY KEY,
    cvss_score NUMERIC NOT NULL DEFAULT 0,
    severity_label TEXT,
    cve_id TEXT,
    ghsa_id TEXT,
    published_at TEXT,
    sources TEXT[] NOT NULL DEFAULT ARRAY[]::text[],
    ecosystems TEXT[] NOT NULL DEFAULT ARRAY[]::text[],
    package_ids TEXT[] NOT NULL DEFAULT ARRAY[]::text[],
    kev BOOLEAN NOT NULL DEFAULT FALSE,
    materialized_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_order_idx
    ON advisory_catalog_rollup (cvss_score DESC, advisory_key ASC);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_kev_order_idx
    ON advisory_catalog_rollup (cvss_score DESC, advisory_key ASC)
    WHERE kev = TRUE;

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_severity_order_idx
    ON advisory_catalog_rollup (LOWER(severity_label), cvss_score DESC, advisory_key ASC)
    WHERE severity_label IS NOT NULL;

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_ecosystems_gin_idx
    ON advisory_catalog_rollup USING gin (ecosystems);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_key_prefix_idx
    ON advisory_catalog_rollup (advisory_key text_pattern_ops);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_cve_prefix_idx
    ON advisory_catalog_rollup (UPPER(cve_id) text_pattern_ops)
    WHERE cve_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_ghsa_prefix_idx
    ON advisory_catalog_rollup (UPPER(ghsa_id) text_pattern_ops)
    WHERE ghsa_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS advisory_catalog_rollup_packages (
    advisory_key TEXT NOT NULL REFERENCES advisory_catalog_rollup(advisory_key) ON DELETE CASCADE,
    token_lower TEXT NOT NULL,
    PRIMARY KEY (advisory_key, token_lower)
);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_packages_token_idx
    ON advisory_catalog_rollup_packages (token_lower text_pattern_ops, advisory_key);

CREATE TABLE IF NOT EXISTS advisory_catalog_rollup_scope_keys (
    scope_id TEXT NOT NULL,
    advisory_key TEXT NOT NULL REFERENCES advisory_catalog_rollup(advisory_key) ON DELETE CASCADE,
    PRIMARY KEY (scope_id, advisory_key)
);

CREATE INDEX IF NOT EXISTS advisory_catalog_rollup_scope_keys_advisory_key_idx
    ON advisory_catalog_rollup_scope_keys (advisory_key);

CREATE TABLE IF NOT EXISTS advisory_catalog_rollup_state (
    singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1),
    contract_version BIGINT NOT NULL,
    backfill_complete BOOLEAN NOT NULL DEFAULT FALSE,
    last_full_sweep_at TIMESTAMPTZ,
    sweep_cursor TEXT NOT NULL DEFAULT '',
    sweep_id BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Append-only dirty queue with no unique constraint on scope_id so concurrent
-- scope activations and generation transitions never contend on a conflict
-- arbiter. Delete-heavy, so autovacuum triggers on a fixed dead-tuple count.
CREATE TABLE IF NOT EXISTS advisory_catalog_dirty_scopes (
    seq BIGSERIAL PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT,
    prior_generation_id TEXT,
    marked_at TIMESTAMPTZ NOT NULL DEFAULT now()
) WITH (
    autovacuum_vacuum_scale_factor = 0,
    autovacuum_vacuum_threshold = 1000,
    autovacuum_analyze_scale_factor = 0,
    autovacuum_analyze_threshold = 5000
);

-- Lightweight capture triggers (SECURITY DEFINER with pinned search_path,
-- matching migrations 272 and 310 so every schema converges and no caller
-- needs direct INSERT privileges on advisory_catalog_dirty_scopes).
SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE OR REPLACE FUNCTION advisory_catalog_capture_scope_change()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $function$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.scope_kind = 'vulnerability_intelligence' AND NEW.active_generation_id IS NOT NULL THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.active_generation_id, NULL);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        IF (NEW.scope_kind = 'vulnerability_intelligence' OR OLD.scope_kind = 'vulnerability_intelligence')
           AND NEW.active_generation_id IS DISTINCT FROM OLD.active_generation_id THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.active_generation_id, OLD.active_generation_id);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.scope_kind = 'vulnerability_intelligence' THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (OLD.scope_id, NULL, OLD.active_generation_id);
        END IF;
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$function$;

CREATE OR REPLACE TRIGGER ingestion_scopes_advisory_catalog_dirty_capture
AFTER INSERT OR UPDATE OF active_generation_id OR DELETE ON ingestion_scopes
FOR EACH ROW EXECUTE FUNCTION advisory_catalog_capture_scope_change();

CREATE OR REPLACE FUNCTION advisory_catalog_capture_generation_change()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $function$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.status = 'active'
           AND EXISTS (
               SELECT 1
               FROM ingestion_scopes AS s
               WHERE s.scope_id = NEW.scope_id
                 AND s.scope_kind = 'vulnerability_intelligence'
           ) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.generation_id, NULL);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        IF NEW.status IS NOT DISTINCT FROM OLD.status THEN
            RETURN NEW;
        END IF;
        IF (NEW.status = 'active' OR OLD.status = 'active')
           AND EXISTS (
               SELECT 1
               FROM ingestion_scopes AS s
               WHERE s.scope_id = NEW.scope_id
                 AND s.scope_kind = 'vulnerability_intelligence'
           ) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (NEW.scope_id, NEW.generation_id, NULL);
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.status = 'active'
           AND EXISTS (
               SELECT 1
               FROM ingestion_scopes AS s
               WHERE s.scope_id = OLD.scope_id
                 AND s.scope_kind = 'vulnerability_intelligence'
           ) THEN
            INSERT INTO advisory_catalog_dirty_scopes (scope_id, generation_id, prior_generation_id)
            VALUES (OLD.scope_id, OLD.generation_id, NULL);
        END IF;
        RETURN OLD;
    END IF;
    RETURN NULL;
END;
$function$;

CREATE OR REPLACE TRIGGER scope_generations_advisory_catalog_dirty_capture
AFTER INSERT OR UPDATE OF status OR DELETE ON scope_generations
FOR EACH ROW EXECUTE FUNCTION advisory_catalog_capture_generation_change();

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION advisory_catalog_capture_scope_change() SET search_path FROM CURRENT;
ALTER FUNCTION advisory_catalog_capture_generation_change() SET search_path FROM CURRENT;

REVOKE ALL ON FUNCTION advisory_catalog_capture_scope_change() FROM PUBLIC;
REVOKE ALL ON FUNCTION advisory_catalog_capture_generation_change() FROM PUBLIC;

SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
