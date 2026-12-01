-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: hash-sharded canonical winners maintainer (16 independent shards).
--
-- Defines the deterministic 5-tuple shard hash function shared identically by
-- Go (SupplyChainImpactWinnersShardID) and Postgres, adds shard_id to the
-- staging and dirty_log queues, evolves supply_chain_impact_winners_materialization
-- to track one row per active shard (preserving K=1 compatibility via default
-- shard_id=0 and shard_count=1), and updates the scope-delete capture trigger
-- to stamp shard_id on staged fact marks.
--
-- All ALTER TABLE column additions carry fast defaults (metadata-only, no table
-- rewrite). Concurrent indexes and the guarded scope unique-index redefinition
-- ride in separate sole-statement migrations (385..390).
CREATE OR REPLACE FUNCTION eshu_supply_chain_impact_winners_shard(
    package_id TEXT,
    repository_id TEXT,
    subject_digest TEXT,
    c0 TEXT,
    advisory_id TEXT
) RETURNS SMALLINT
LANGUAGE sql
IMMUTABLE
PARALLEL SAFE
AS $$
    SELECT (
        pg_catalog.get_byte(
            pg_catalog.sha256(
                pg_catalog.convert_to(
                    pg_catalog.octet_length(COALESCE(package_id, ''))::text || ':' || COALESCE(package_id, '') || '|' ||
                    pg_catalog.octet_length(COALESCE(repository_id, ''))::text || ':' || COALESCE(repository_id, '') || '|' ||
                    pg_catalog.octet_length(COALESCE(subject_digest, ''))::text || ':' || COALESCE(subject_digest, '') || '|' ||
                    pg_catalog.octet_length(COALESCE(c0, ''))::text || ':' || COALESCE(c0, '') || '|' ||
                    pg_catalog.octet_length(COALESCE(advisory_id, ''))::text || ':' || COALESCE(advisory_id, ''),
                    'UTF8'
                )
            ),
            0
        ) & 15
    )::smallint;
$$;

ALTER TABLE supply_chain_impact_winners_dirty_staging
    ADD COLUMN IF NOT EXISTS shard_id SMALLINT NOT NULL DEFAULT 0 CHECK (shard_id >= 0 AND shard_id < 16);

ALTER TABLE supply_chain_impact_winners_dirty_log
    ADD COLUMN IF NOT EXISTS shard_id SMALLINT NOT NULL DEFAULT 0 CHECK (shard_id >= 0 AND shard_id < 16);

ALTER TABLE supply_chain_impact_winners_materialization
    ADD COLUMN IF NOT EXISTS shard_id SMALLINT NOT NULL DEFAULT 0 CHECK (shard_id >= 0 AND shard_id < 16),
    ADD COLUMN IF NOT EXISTS shard_count SMALLINT NOT NULL DEFAULT 1 CHECK (shard_count IN (1, 16));

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_catalog.pg_constraint AS c
        JOIN pg_catalog.pg_class AS t ON t.oid = c.conrelid
        JOIN pg_catalog.pg_namespace AS n ON n.oid = t.relnamespace
        WHERE n.nspname = current_schema()
          AND t.relname = 'supply_chain_impact_winners_materialization'
          AND c.contype = 'p'
          AND pg_catalog.pg_get_constraintdef(c.oid) NOT LIKE '%shard_id%'
    ) THEN
        ALTER TABLE supply_chain_impact_winners_materialization
            DROP CONSTRAINT supply_chain_impact_winners_materialization_pkey,
            ADD PRIMARY KEY (singleton, shard_id);
    END IF;
END;
$$;

SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE OR REPLACE FUNCTION supply_chain_impact_winners_capture_scope_delete()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $function$
DECLARE
    v_source TEXT;
BEGIN
    IF OLD.scope_id = 'operator:vulnerability_suppressions' THEN
        v_source := 'operator';
    ELSE
        v_source := 'activation';
    END IF;
    INSERT INTO supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, shard_id)
    SELECT 'fact', v_source,
           k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id,
           eshu_supply_chain_impact_winners_shard(k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id)
    FROM (
        SELECT DISTINCT
               COALESCE(fact.payload->>'package_id', '') AS package_id,
               COALESCE(fact.payload->>'repository_id', '') AS repository_id,
               COALESCE(fact.payload->>'subject_digest', '') AS subject_digest,
               COALESCE(NULLIF(fact.payload->>'cve_id', ''), NULLIF(fact.payload->>'advisory_id', ''), '') AS c0,
               COALESCE(fact.payload->>'advisory_id', '') AS advisory_id
        FROM fact_records AS fact
        WHERE fact.scope_id = OLD.scope_id
          AND fact.fact_kind = 'reducer_supply_chain_impact_finding'
          AND fact.is_tombstone = FALSE
        UNION
        SELECT DISTINCT
               COALESCE(fact.payload->>'package_id', '') AS package_id,
               COALESCE(fact.payload->>'repository_id', '') AS repository_id,
               COALESCE(fact.payload->>'subject_digest', '') AS subject_digest,
               COALESCE(NULLIF(fact.payload->>'cve_id', ''), NULLIF(fact.payload->>'advisory_id', ''), '') AS c0,
               COALESCE(fact.payload->>'advisory_id', '') AS advisory_id
        FROM supply_chain_impact_finding_supports AS fact
        WHERE fact.scope_id = OLD.scope_id
    ) AS k;
    RETURN OLD;
END;
$function$;

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION supply_chain_impact_winners_capture_scope_delete() SET search_path FROM CURRENT;

REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_scope_delete() FROM PUBLIC;

SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
