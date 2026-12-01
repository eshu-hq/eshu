-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11940: update the public-only scanner winners capture functions (migration
-- 353) to populate deterministic shard_id on staged fact rows using
-- public.eshu_supply_chain_impact_winners_shard.
CREATE OR REPLACE FUNCTION supply_chain_impact_winners_capture_scanner()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $function$
BEGIN
    INSERT INTO public.supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, shard_id)
    SELECT 'fact', 'scanner',
           k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id,
           public.eshu_supply_chain_impact_winners_shard(k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id)
    FROM (
        SELECT DISTINCT
               COALESCE(fact.payload->>'package_id', '') AS package_id,
               COALESCE(fact.payload->>'repository_id', '') AS repository_id,
               COALESCE(fact.payload->>'subject_digest', '') AS subject_digest,
               COALESCE(NULLIF(fact.payload->>'cve_id', ''), NULLIF(fact.payload->>'advisory_id', ''), '') AS c0,
               COALESCE(fact.payload->>'advisory_id', '') AS advisory_id
        FROM new_rows
        JOIN public.supply_chain_impact_finding_supports AS fact ON fact.fact_id = new_rows.finding_fact_id
    ) AS k;
    RETURN NULL;
END;
$function$;

CREATE OR REPLACE FUNCTION supply_chain_impact_winners_capture_scanner_delete()
RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $function$
BEGIN
    INSERT INTO public.supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, shard_id)
    SELECT 'fact', 'scanner',
           k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id,
           public.eshu_supply_chain_impact_winners_shard(k.package_id, k.repository_id, k.subject_digest, k.c0, k.advisory_id)
    FROM (
        SELECT DISTINCT
               COALESCE(fact.payload->>'package_id', '') AS package_id,
               COALESCE(fact.payload->>'repository_id', '') AS repository_id,
               COALESCE(fact.payload->>'subject_digest', '') AS subject_digest,
               COALESCE(NULLIF(fact.payload->>'cve_id', ''), NULLIF(fact.payload->>'advisory_id', ''), '') AS c0,
               COALESCE(fact.payload->>'advisory_id', '') AS advisory_id
        FROM old_rows
        JOIN public.supply_chain_impact_finding_supports AS fact ON fact.fact_id = old_rows.finding_fact_id
    ) AS k;
    RETURN NULL;
END;
$function$;

REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_scanner() FROM PUBLIC;
REVOKE ALL ON FUNCTION supply_chain_impact_winners_capture_scanner_delete() FROM PUBLIC;
