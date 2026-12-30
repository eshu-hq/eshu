-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Idempotent one-time backfill of active security_alert reconciliation facts
-- into security_alert_reconciliations_current. Upgrades from pre-004 databases
-- may already have multi-partition active generations whose completed
-- partitions exist only in fact_records; backfilling them here prevents a
-- single retrying partition from hiding already-succeeded partitions behind
-- per-generation NOT EXISTS checks.
--
-- Acquires the same per-scope transaction advisory lock as
-- internal/storage/postgres/security/alerts/reconciliation in deterministic
-- scope_id order, then executes a separate INSERT ... SELECT per scope so
-- READ COMMITTED snapshots active_generation_id and generation.status after
-- lock acquisition and never inserts superseded generation rows during a live
-- flip.
DO $$
DECLARE
    v_scope_id TEXT;
BEGIN
    FOR v_scope_id IN
        SELECT scope.scope_id
        FROM ingestion_scopes AS scope
        WHERE scope.active_generation_id IS NOT NULL
          AND (scope.scope_kind = 'security_alert' OR scope.collector_kind = 'security_alert')
        ORDER BY scope.scope_id
    LOOP
        PERFORM pg_advisory_xact_lock(
            hashtextextended('security_alert_reconciliations_current|' || v_scope_id, 0)
        );

        INSERT INTO security_alert_reconciliations_current (
            scope_id,
            generation_id,
            fact_id,
            provider,
            provider_alert_id,
            provider_alert_number,
            provider_repository_id,
            payload_scope_id,
            repository_id,
            package_id,
            provider_state,
            reconciliation_status,
            source_freshness,
            collection_coverage_state,
            cve_ids,
            ghsa_ids,
            observed_at,
            ingested_at
        )
        SELECT
            fact.scope_id,
            fact.generation_id,
            fact.fact_id,
            COALESCE(BTRIM(fact.payload->>'provider'), ''),
            COALESCE(BTRIM(fact.payload->>'provider_alert_id'), ''),
            COALESCE(BTRIM(fact.payload->>'provider_alert_number'), ''),
            COALESCE(BTRIM(fact.payload->>'provider_repository_id'), ''),
            COALESCE(NULLIF(BTRIM(fact.payload->>'scope_id'), ''), fact.scope_id),
            COALESCE(BTRIM(fact.payload->>'repository_id'), ''),
            COALESCE(BTRIM(fact.payload->>'package_id'), ''),
            COALESCE(BTRIM(fact.payload->>'provider_state'), ''),
            COALESCE(BTRIM(fact.payload->>'reconciliation_status'), ''),
            COALESCE(BTRIM(fact.payload->>'source_freshness'), ''),
            COALESCE(BTRIM(fact.payload->>'collection_coverage_state'), ''),
            CASE
                WHEN jsonb_typeof(fact.payload->'cve_ids') = 'array'
                    THEN ARRAY(
                        SELECT DISTINCT BTRIM(elem)
                        FROM jsonb_array_elements_text(fact.payload->'cve_ids') AS elem
                        WHERE BTRIM(elem) <> ''
                        ORDER BY 1
                    )
                ELSE '{}'::text[]
            END,
            CASE
                WHEN jsonb_typeof(fact.payload->'ghsa_ids') = 'array'
                    THEN ARRAY(
                        SELECT DISTINCT BTRIM(elem)
                        FROM jsonb_array_elements_text(fact.payload->'ghsa_ids') AS elem
                        WHERE BTRIM(elem) <> ''
                        ORDER BY 1
                    )
                ELSE '{}'::text[]
            END,
            fact.observed_at,
            fact.ingested_at
        FROM ingestion_scopes AS scope
        JOIN scope_generations AS generation
          ON generation.scope_id = scope.scope_id
         AND generation.generation_id = scope.active_generation_id
        JOIN fact_records AS fact
          ON fact.scope_id = scope.scope_id
         AND fact.generation_id = scope.active_generation_id
        WHERE scope.scope_id = v_scope_id
          AND scope.active_generation_id IS NOT NULL
          AND (scope.scope_kind = 'security_alert' OR scope.collector_kind = 'security_alert')
          AND generation.status = 'active'
          AND fact.fact_kind = 'reducer_security_alert_reconciliation'
          AND fact.is_tombstone = FALSE
          AND fact.domain_family = 'reducer_derived'
        ON CONFLICT (scope_id, generation_id, fact_id) DO NOTHING;
    END LOOP;
END
$$;
