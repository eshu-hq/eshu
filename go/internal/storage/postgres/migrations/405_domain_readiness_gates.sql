-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11941: materialized per-domain readiness gates maintained atomically by
-- statement-level triggers on graph_projection_phase_state.
--
-- Replaces repeated multi-keyspace/prefix correlated lookups against
-- graph_projection_phase_state during reducer claim readiness gating with a
-- single primary-key probe on (scope_id, generation_id, domain, gate_unit_id)
-- AND ready = TRUE.
--
-- Keying:
--   - payload_entity_key domains store acceptance_unit_id in gate_unit_id
--   - scope_prefix domains store scope_id (prefix stripped) in gate_unit_id
--   - only graph_projection_phase_state rows with source_run_id = generation_id
--     and phase = 'canonical_nodes_committed' contribute bits
--
-- No foreign keys are declared on domain_readiness_gates (avoiding KEY SHARE
-- lock contention on ingestion_scopes/scope_generations and keeping the
-- retention cascade census exact, matching migration 402). The AFTER DELETE
-- trigger on graph_projection_phase_state clears/deletes gate rows atomically
-- for both rebuild/reset deletes and scope_generations ON DELETE CASCADE.
--
-- Lock ordering: every trigger statement groups affected keys and locks/upserts
-- domain_readiness_gates strictly in (scope_id COLLATE "C", generation_id
-- COLLATE "C", domain COLLATE "C", gate_unit_id COLLATE "C") order so
-- concurrent multi-row phase batch upserts and deletes never deadlock (40P01).
--
-- Split from migration 406 (idempotent backfill) per #7961 so DDL never holds
-- a table lock across bulk DML.

SELECT set_config('eshu.prev_search_path', current_setting('search_path'), true);

CREATE TABLE IF NOT EXISTS domain_readiness_gates (
    scope_id       TEXT NOT NULL,
    generation_id  TEXT NOT NULL,
    domain         TEXT NOT NULL,
    gate_unit_id   TEXT NOT NULL,
    satisfied_mask INT NOT NULL DEFAULT 0,
    required_mask  INT NOT NULL,
    ready          BOOLEAN GENERATED ALWAYS AS (satisfied_mask = required_mask) STORED,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (scope_id, generation_id, domain, gate_unit_id)
);

CREATE OR REPLACE FUNCTION domain_readiness_gate_bits(
    p_scope_id TEXT,
    p_acceptance_unit_id TEXT,
    p_source_run_id TEXT,
    p_generation_id TEXT,
    p_keyspace TEXT,
    p_phase TEXT
)
RETURNS TABLE (
    domain TEXT,
    gate_unit_id TEXT,
    req_bit INT,
    required_mask INT
)
LANGUAGE plpgsql
IMMUTABLE
AS $function$
BEGIN
    IF p_source_run_id IS DISTINCT FROM p_generation_id
       OR p_phase IS DISTINCT FROM 'canonical_nodes_committed' THEN
        RETURN;
    END IF;

    IF p_keyspace = 'cloud_resource_uid' THEN
        RETURN QUERY
        SELECT d.domain, p_acceptance_unit_id, 1, 1
        FROM (VALUES
            ('aws_relationship_materialization'::TEXT),
            ('aws_cloud_image_materialization'::TEXT),
            ('azure_relationship_materialization'::TEXT),
            ('gcp_relationship_materialization'::TEXT),
            ('workload_cloud_relationship_materialization'::TEXT),
            ('observability_coverage_materialization'::TEXT),
            ('iam_can_assume_materialization'::TEXT),
            ('iam_escalation_materialization'::TEXT),
            ('iam_can_perform_materialization'::TEXT),
            ('s3_logs_to_materialization'::TEXT),
            ('s3_external_principal_grant_materialization'::TEXT),
            ('rds_posture_materialization'::TEXT),
            ('iam_instance_profile_role_materialization'::TEXT),
            ('ec2_internet_exposure_materialization'::TEXT),
            ('ec2_instance_identity_materialization'::TEXT),
            ('s3_internet_exposure_materialization'::TEXT)
        ) AS d(domain);

        RETURN QUERY
        SELECT 'security_group_reachability_materialization'::TEXT, p_acceptance_unit_id, 4, 7;

        IF p_acceptance_unit_id = 'ec2_instance_node_materialization:' || p_scope_id THEN
            RETURN QUERY
            VALUES
                ('ec2_uses_profile_materialization'::TEXT, p_scope_id, 1, 3),
                ('ec2_block_device_kms_posture_materialization'::TEXT, p_scope_id, 1, 3);
        ELSIF p_acceptance_unit_id = 'aws_resource_materialization:' || p_scope_id THEN
            RETURN QUERY
            VALUES
                ('ec2_uses_profile_materialization'::TEXT, p_scope_id, 2, 3),
                ('ec2_block_device_kms_posture_materialization'::TEXT, p_scope_id, 2, 3);
        END IF;
    ELSIF p_keyspace = 'kubernetes_workload_uid' THEN
        RETURN QUERY
        SELECT 'kubernetes_correlation_materialization'::TEXT, p_acceptance_unit_id, 1, 1;
    ELSIF p_keyspace = 'security_group_rule_uid' THEN
        RETURN QUERY
        SELECT 'security_group_reachability_materialization'::TEXT, p_acceptance_unit_id, 1, 7;
    ELSIF p_keyspace = 'security_group_endpoint_uid' THEN
        RETURN QUERY
        SELECT 'security_group_reachability_materialization'::TEXT, p_acceptance_unit_id, 2, 7;
    END IF;
END;
$function$;

CREATE OR REPLACE FUNCTION domain_readiness_gates_on_phase_insert()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
BEGIN
    INSERT INTO domain_readiness_gates (
        scope_id, generation_id, domain, gate_unit_id,
        satisfied_mask, required_mask, updated_at
    )
    SELECT agg.scope_id, agg.generation_id, agg.domain, agg.gate_unit_id,
           agg.add_mask, agg.required_mask, NOW()
    FROM (
        SELECT r.scope_id,
               r.generation_id,
               b.domain,
               b.gate_unit_id,
               bit_or(b.req_bit) AS add_mask,
               max(b.required_mask) AS required_mask
        FROM new_rows AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
        GROUP BY r.scope_id, r.generation_id, b.domain, b.gate_unit_id
    ) AS agg
    ORDER BY agg.scope_id COLLATE "C",
             agg.generation_id COLLATE "C",
             agg.domain COLLATE "C",
             agg.gate_unit_id COLLATE "C"
    ON CONFLICT (scope_id, generation_id, domain, gate_unit_id) DO UPDATE
    SET satisfied_mask = domain_readiness_gates.satisfied_mask | EXCLUDED.satisfied_mask,
        required_mask  = EXCLUDED.required_mask,
        updated_at     = NOW();

    RETURN NULL;
END;
$function$;

CREATE OR REPLACE FUNCTION domain_readiness_gates_on_phase_delete()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
BEGIN
    PERFORM 1
    FROM domain_readiness_gates AS g
    JOIN (
        SELECT DISTINCT r.scope_id, r.generation_id, b.domain, b.gate_unit_id
        FROM old_rows AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
    ) AS c
      ON c.scope_id = g.scope_id
     AND c.generation_id = g.generation_id
     AND c.domain = g.domain
     AND c.gate_unit_id = g.gate_unit_id
    ORDER BY g.scope_id COLLATE "C",
             g.generation_id COLLATE "C",
             g.domain COLLATE "C",
             g.gate_unit_id COLLATE "C"
    FOR UPDATE OF g;

    WITH cleared AS (
        SELECT r.scope_id,
               r.generation_id,
               b.domain,
               b.gate_unit_id,
               bit_or(b.req_bit) AS clear_mask
        FROM old_rows AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
        GROUP BY r.scope_id, r.generation_id, b.domain, b.gate_unit_id
    )
    UPDATE domain_readiness_gates AS g
    SET satisfied_mask = g.satisfied_mask & ~c.clear_mask,
        updated_at = NOW()
    FROM cleared AS c
    WHERE g.scope_id = c.scope_id
      AND g.generation_id = c.generation_id
      AND g.domain = c.domain
      AND g.gate_unit_id = c.gate_unit_id;

    WITH affected AS (
        SELECT DISTINCT r.scope_id, r.generation_id, b.domain, b.gate_unit_id
        FROM old_rows AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
    )
    DELETE FROM domain_readiness_gates AS g
    USING affected AS a
    WHERE g.scope_id = a.scope_id
      AND g.generation_id = a.generation_id
      AND g.domain = a.domain
      AND g.gate_unit_id = a.gate_unit_id
      AND g.satisfied_mask = 0;

    RETURN NULL;
END;
$function$;

CREATE OR REPLACE FUNCTION domain_readiness_gates_on_phase_update()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
AS $function$
BEGIN
    -- Fast path: timestamp-only ON CONFLICT refreshes never alter key columns.
    IF NOT EXISTS (
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
        EXCEPT
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
    ) AND NOT EXISTS (
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
        EXCEPT
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
    ) THEN
        RETURN NULL;
    END IF;

    PERFORM 1
    FROM domain_readiness_gates AS g
    JOIN (
        SELECT DISTINCT r.scope_id, r.generation_id, b.domain, b.gate_unit_id
        FROM (
            SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
            EXCEPT
            SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
        ) AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
    ) AS c
      ON c.scope_id = g.scope_id
     AND c.generation_id = g.generation_id
     AND c.domain = g.domain
     AND c.gate_unit_id = g.gate_unit_id
    ORDER BY g.scope_id COLLATE "C",
             g.generation_id COLLATE "C",
             g.domain COLLATE "C",
             g.gate_unit_id COLLATE "C"
    FOR UPDATE OF g;

    WITH removed AS (
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
        EXCEPT
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
    ),
    cleared AS (
        SELECT r.scope_id,
               r.generation_id,
               b.domain,
               b.gate_unit_id,
               bit_or(b.req_bit) AS clear_mask
        FROM removed AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
        GROUP BY r.scope_id, r.generation_id, b.domain, b.gate_unit_id
    )
    UPDATE domain_readiness_gates AS g
    SET satisfied_mask = g.satisfied_mask & ~c.clear_mask,
        updated_at = NOW()
    FROM cleared AS c
    WHERE g.scope_id = c.scope_id
      AND g.generation_id = c.generation_id
      AND g.domain = c.domain
      AND g.gate_unit_id = c.gate_unit_id;

    WITH removed AS (
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
        EXCEPT
        SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
    ),
    affected AS (
        SELECT DISTINCT r.scope_id, r.generation_id, b.domain, b.gate_unit_id
        FROM removed AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
    )
    DELETE FROM domain_readiness_gates AS g
    USING affected AS a
    WHERE g.scope_id = a.scope_id
      AND g.generation_id = a.generation_id
      AND g.domain = a.domain
      AND g.gate_unit_id = a.gate_unit_id
      AND g.satisfied_mask = 0;

    INSERT INTO domain_readiness_gates (
        scope_id, generation_id, domain, gate_unit_id,
        satisfied_mask, required_mask, updated_at
    )
    SELECT agg.scope_id, agg.generation_id, agg.domain, agg.gate_unit_id,
           agg.add_mask, agg.required_mask, NOW()
    FROM (
        SELECT r.scope_id,
               r.generation_id,
               b.domain,
               b.gate_unit_id,
               bit_or(b.req_bit) AS add_mask,
               max(b.required_mask) AS required_mask
        FROM (
            SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM new_rows
            EXCEPT
            SELECT scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase FROM old_rows
        ) AS r
        CROSS JOIN LATERAL domain_readiness_gate_bits(
            r.scope_id, r.acceptance_unit_id, r.source_run_id,
            r.generation_id, r.keyspace, r.phase
        ) AS b
        GROUP BY r.scope_id, r.generation_id, b.domain, b.gate_unit_id
    ) AS agg
    ORDER BY agg.scope_id COLLATE "C",
             agg.generation_id COLLATE "C",
             agg.domain COLLATE "C",
             agg.gate_unit_id COLLATE "C"
    ON CONFLICT (scope_id, generation_id, domain, gate_unit_id) DO UPDATE
    SET satisfied_mask = domain_readiness_gates.satisfied_mask | EXCLUDED.satisfied_mask,
        required_mask  = EXCLUDED.required_mask,
        updated_at     = NOW();

    RETURN NULL;
END;
$function$;

DO $trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'graph_projection_phase_state'::regclass
          AND tgname = 'graph_projection_phase_state_domain_readiness_insert'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER graph_projection_phase_state_domain_readiness_insert
        AFTER INSERT ON graph_projection_phase_state
        REFERENCING NEW TABLE AS new_rows
        FOR EACH STATEMENT
        EXECUTE FUNCTION domain_readiness_gates_on_phase_insert();
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'graph_projection_phase_state'::regclass
          AND tgname = 'graph_projection_phase_state_domain_readiness_update'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER graph_projection_phase_state_domain_readiness_update
        AFTER UPDATE ON graph_projection_phase_state
        REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
        FOR EACH STATEMENT
        EXECUTE FUNCTION domain_readiness_gates_on_phase_update();
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'graph_projection_phase_state'::regclass
          AND tgname = 'graph_projection_phase_state_domain_readiness_delete'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER graph_projection_phase_state_domain_readiness_delete
        AFTER DELETE ON graph_projection_phase_state
        REFERENCING OLD TABLE AS old_rows
        FOR EACH STATEMENT
        EXECUTE FUNCTION domain_readiness_gates_on_phase_delete();
    END IF;
END;
$trigger$;

SELECT set_config('search_path', 'pg_catalog, ' || quote_ident(current_schema()) || ', pg_temp', true);
ALTER FUNCTION domain_readiness_gate_bits(TEXT, TEXT, TEXT, TEXT, TEXT, TEXT) SET search_path FROM CURRENT;
ALTER FUNCTION domain_readiness_gates_on_phase_insert() SET search_path FROM CURRENT;
ALTER FUNCTION domain_readiness_gates_on_phase_update() SET search_path FROM CURRENT;
ALTER FUNCTION domain_readiness_gates_on_phase_delete() SET search_path FROM CURRENT;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_insert() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_update() FROM PUBLIC;
REVOKE ALL ON FUNCTION domain_readiness_gates_on_phase_delete() FROM PUBLIC;
SELECT set_config('search_path', current_setting('eshu.prev_search_path'), true);
