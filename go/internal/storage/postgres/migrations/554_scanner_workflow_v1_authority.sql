-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #13294: split claim-plane (ADR-0001) scanner_image authority admission and
-- attempt status transition entrypoints. Under workflow.v1, collector_instances
-- and workflow_* tables live in eshu-workflow's database rather than core
-- Postgres, so eshu-derived-planner passes the workflow.v1-sourced enabled
-- producer set (kind:instance_id) and scanner registry_domains JSONB into core
-- Postgres for canonical source/grant/tenant proof without querying
-- public.collector_instances or public.workflow_* tables.
--
-- Pure additive DDL (no table rewrites, no locks on existing relations,
-- shipped migrations 240a..553 untouched per #7002). An upgrade-safe block at
-- the end grants EXECUTE on the new functions to already-contracted active
-- roles matching the new role_acl_inventory rows so assert_protected_capability_v1
-- stays green without requiring an immediate role-policy reinstall.
--
-- Rollback: pre-554 binaries never invoke validate_scanner_source_admission_v2
-- or record_scanner_attempt_status_v1. Dropping the two functions and their
-- role_acl_inventory rows after rolling back binaries restores pre-554 state.

INSERT INTO eshu_security.role_acl_inventory
    (inventory_version,profile,object_kind,object_identity,privilege_name,required)
SELECT 1,p.profile,'function',f.object_identity,'EXECUTE',
       p.profile='schema-bootstrap' OR
       (p.profile='authority-control' AND f.capability IN ('control','control-or-worker')) OR
       (p.profile='runtime-writer' AND f.capability='control-or-worker')
FROM (VALUES ('runtime-writer'),('runtime-reader'),('authority-control'),
             ('typed-source-producer'),('schema-bootstrap')) AS p(profile)
CROSS JOIN (VALUES
    ('eshu_security.validate_scanner_source_admission_v2(bigint,text,text[],jsonb,text,text,text,text,text,text,text,text,text[],bigint,uuid)','control'),
    ('eshu_security.record_scanner_attempt_status_v1(text,text,timestamp with time zone,bigint,uuid)','control-or-worker')
) AS f(object_identity,capability)
ON CONFLICT (inventory_version,profile,object_kind,object_identity,privilege_name)
DO NOTHING;

-- Authority-state denials in validate_scanner_source_admission_v2 return no
-- rows instead of raising, matching validate_scanner_source_admission_v1
-- (#9299 P2-3) while reading zero public.collector_instances or workflow_*
-- rows. Caller-shape and identity-invariant denials still raise.
CREATE OR REPLACE FUNCTION eshu_security.validate_scanner_source_admission_v2(
    p_observation_id BIGINT,p_scanner_instance TEXT,
    p_enabled_producers TEXT[],p_scanner_registry_domains JSONB,
    p_namespace TEXT,p_tenant TEXT,p_workspace TEXT,p_subject TEXT,
    p_policy_hash TEXT,p_auth_domain TEXT,p_manifest_digest TEXT,
    p_verification_id TEXT,p_local_scope_ids TEXT[],
    p_role_revision BIGINT,p_database_identity UUID)
RETURNS TABLE (
    source_instance_id TEXT,source_scope_id TEXT,source_generation_id TEXT,
    source_registry TEXT,source_repository TEXT,source_runtime_ref TEXT,
    source_runtime_digest TEXT,source_runtime_digest_kind TEXT,
    source_payload_sha256 TEXT,domain_config_sha256 TEXT,
    domain_config JSONB,producer_principal_oid OID,
    source_activation_epoch BIGINT,producer_grant_epoch BIGINT,
    source_instance_epoch BIGINT,tenant_epoch BIGINT,
    workspace_epoch BIGINT,scope_grant_epoch BIGINT,
    registry_epoch BIGINT,role_policy_revision BIGINT,
    database_identity UUID,manifest_verification_epoch BIGINT)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    observation_row public.scanner_running_image_observations%ROWTYPE;
    generation_row public.scanner_running_image_generations%ROWTYPE;
    grant_row public.scanner_running_image_producer_grants%ROWTYPE;
    active_row public.scanner_running_image_active_scopes%ROWTYPE;
    epoch_row public.scanner_authority_epochs%ROWTYPE;
    verification_row public.scanner_running_image_manifest_verifications%ROWTYPE;
    v_source_epoch BIGINT := 1;
    v_scanner_epoch BIGINT := 1;
    v_tenant_epoch BIGINT := 0;
    v_workspace_epoch BIGINT := 0;
    v_scope_grant_epoch BIGINT := 0;
    v_domain_count INTEGER;
    v_domain JSONB;
    v_expected_producer_key TEXT;
    v_verification_epoch BIGINT := 0;
BEGIN
    PERFORM eshu_security.authorize_scanner_discovery_v1(
        p_role_revision,p_database_identity);
    IF p_observation_id<=0 OR p_scanner_instance IS NULL
       OR p_scanner_instance='' OR p_auth_domain IS NULL
       OR p_auth_domain='' OR p_manifest_digest !~ '^sha256:[0-9a-f]{64}$'
       OR p_namespace NOT IN ('local','hosted')
       OR p_scanner_registry_domains IS NULL
       OR jsonb_typeof(p_scanner_registry_domains)<>'array' THEN
        RAISE EXCEPTION 'scanner canonical admission input invalid';
    END IF;
    SELECT * INTO observation_row
    FROM public.scanner_running_image_observations AS observation
    WHERE observation.observation_id=p_observation_id;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    SELECT * INTO generation_row
    FROM public.scanner_running_image_generations AS generation
    WHERE generation.producer_instance_id=observation_row.producer_instance_id
      AND generation.source_scope_id=observation_row.source_scope_id
      AND generation.source_generation_id=observation_row.source_generation_id;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    SELECT * INTO grant_row
    FROM public.scanner_running_image_producer_grants AS allowed
    WHERE allowed.principal_oid=generation_row.principal_oid
      AND allowed.producer_instance_id=observation_row.producer_instance_id
      AND allowed.source_scope_id=observation_row.source_scope_id
      AND allowed.producer_class=observation_row.producer_class
      AND allowed.observation_class=observation_row.observation_class
      AND allowed.grant_epoch=generation_row.producer_grant_epoch
      AND allowed.contract_version=1 AND allowed.active FOR SHARE;
    IF NOT FOUND THEN RETURN; END IF;
    SELECT * INTO generation_row
    FROM public.scanner_running_image_generations AS generation
    WHERE generation.producer_instance_id=observation_row.producer_instance_id
      AND generation.source_scope_id=observation_row.source_scope_id
      AND generation.source_generation_id=observation_row.source_generation_id
      AND generation.principal_oid=grant_row.principal_oid
      AND generation.producer_grant_epoch=grant_row.grant_epoch
      AND generation.status='published' FOR SHARE;
    IF NOT FOUND THEN RETURN; END IF;
    SELECT * INTO observation_row
    FROM public.scanner_running_image_observations AS observation
    WHERE observation.observation_id=p_observation_id
      AND observation.producer_instance_id=generation_row.producer_instance_id
      AND observation.source_scope_id=generation_row.source_scope_id
      AND observation.source_generation_id=generation_row.source_generation_id
      AND observation.producer_class=generation_row.producer_class
      AND observation.observation_class=generation_row.observation_class
    FOR SHARE;
    IF NOT FOUND THEN RETURN; END IF;
    SELECT * INTO active_row
    FROM public.scanner_running_image_active_scopes AS active_source
    WHERE active_source.producer_instance_id=observation_row.producer_instance_id
      AND active_source.source_scope_id=observation_row.source_scope_id
      AND active_source.published_generation_id=observation_row.source_generation_id
      AND active_source.active FOR SHARE;
    IF NOT FOUND THEN RETURN; END IF;
    IF p_namespace='local' THEN
        IF COALESCE(p_tenant,'')<>'' OR COALESCE(p_workspace,'')<>''
           OR COALESCE(p_subject,'')<>'' OR COALESCE(p_policy_hash,'')<>'' THEN
            RAISE EXCEPTION 'scanner local boundary invalid';
        END IF;
        IF NOT observation_row.source_scope_id=ANY(COALESCE(p_local_scope_ids,ARRAY[]::text[])) THEN
            RETURN;
        END IF;
    ELSE
        IF COALESCE(p_tenant,'')='' OR COALESCE(p_workspace,'')=''
           OR COALESCE(p_subject,'')='' OR COALESCE(p_policy_hash,'')='' THEN
            RAISE EXCEPTION 'scanner hosted boundary invalid';
        END IF;
        PERFORM 1 FROM public.tenants AS tenant
        WHERE tenant.tenant_id=p_tenant AND tenant.status='active'
          AND tenant.tombstoned_at IS NULL
          AND tenant.policy_revision_hash=p_policy_hash FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        SELECT * INTO epoch_row FROM public.scanner_authority_epochs AS epoch
        WHERE epoch.authority_kind='tenant'
          AND epoch.authority_key=jsonb_build_array(p_tenant)::text
          AND epoch.active FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        v_tenant_epoch:=epoch_row.authority_epoch;
        PERFORM 1 FROM public.workspaces AS workspace
        WHERE workspace.tenant_id=p_tenant AND workspace.workspace_id=p_workspace
          AND workspace.status='active' AND workspace.tombstoned_at IS NULL
          AND workspace.policy_revision_hash=p_policy_hash FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        SELECT * INTO epoch_row FROM public.scanner_authority_epochs AS epoch
        WHERE epoch.authority_kind='workspace'
          AND epoch.authority_key=jsonb_build_array(p_tenant,p_workspace)::text
          AND epoch.active FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        v_workspace_epoch:=epoch_row.authority_epoch;
        PERFORM 1 FROM public.tenant_scope_grants AS source_grant
        WHERE source_grant.tenant_id=p_tenant
          AND source_grant.workspace_id=p_workspace
          AND source_grant.scope_id=observation_row.source_scope_id
          AND source_grant.subject_class=p_subject
          AND source_grant.policy_revision_hash=p_policy_hash
          AND source_grant.tombstoned_at IS NULL
          AND source_grant.effective_at<=clock_timestamp()
          AND (source_grant.expires_at IS NULL OR
               source_grant.expires_at>clock_timestamp()) FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        SELECT * INTO epoch_row FROM public.scanner_authority_epochs AS epoch
        WHERE epoch.authority_kind='scope_grant'
          AND epoch.authority_key=jsonb_build_array(
              p_tenant,p_workspace,observation_row.source_scope_id,p_subject)::text
          AND epoch.active FOR SHARE;
        IF NOT FOUND THEN RETURN; END IF;
        v_scope_grant_epoch:=epoch_row.authority_epoch;
    END IF;
    IF p_scanner_instance=observation_row.producer_instance_id THEN
        RAISE EXCEPTION 'scanner and source instances cannot coincide';
    END IF;
    v_expected_producer_key := (CASE
        WHEN observation_row.producer_class='kubernetes_pod' THEN 'kubernetes_live'
        ELSE 'aws'
    END) || ':' || observation_row.producer_instance_id;
    IF NOT (v_expected_producer_key = ANY(COALESCE(p_enabled_producers,ARRAY[]::text[]))) THEN
        RETURN;
    END IF;
    SELECT epoch.authority_epoch INTO v_source_epoch
    FROM public.scanner_authority_epochs AS epoch
    WHERE epoch.authority_kind='collector_instance'
      AND epoch.authority_key=jsonb_build_array(observation_row.producer_instance_id)::text
      AND epoch.active FOR SHARE;
    IF NOT FOUND THEN
        v_source_epoch := 1;
    END IF;
    SELECT epoch.authority_epoch INTO v_scanner_epoch
    FROM public.scanner_authority_epochs AS epoch
    WHERE epoch.authority_kind='collector_instance'
      AND epoch.authority_key=jsonb_build_array(p_scanner_instance)::text
      AND epoch.active FOR SHARE;
    IF NOT FOUND THEN
        v_scanner_epoch := 1;
    END IF;
    SELECT count(*),min(domain.value::text)::jsonb
      INTO v_domain_count,v_domain
    FROM jsonb_array_elements(p_scanner_registry_domains) AS domain(value)
    WHERE domain.value->>'authorization_domain'=p_auth_domain
      AND domain.value->>'registry'=observation_row.registry;
    IF v_domain_count<>1 OR
       (SELECT count(*) FROM jsonb_array_elements(p_scanner_registry_domains) AS peer(value)
        WHERE peer.value->>'authorization_domain'=p_auth_domain)<>1 THEN
        RETURN;
    END IF;
    IF observation_row.runtime_digest_kind='manifest' THEN
        IF observation_row.runtime_digest<>p_manifest_digest
           OR COALESCE(p_verification_id,'')<>'' THEN
            RETURN;
        END IF;
    ELSIF observation_row.runtime_digest_kind='config' THEN
        SELECT * INTO verification_row
        FROM public.scanner_running_image_manifest_verifications AS verified
        WHERE verified.verification_id=p_verification_id
          AND verified.observation_id=p_observation_id
          AND verified.registry=observation_row.registry
          AND verified.repository=observation_row.repository
          AND verified.config_digest=observation_row.runtime_digest
          AND verified.manifest_digest=p_manifest_digest FOR SHARE;
        IF NOT FOUND OR (SELECT count(*) FROM
             public.scanner_running_image_manifest_verifications AS peer
             WHERE peer.observation_id=p_observation_id)<>1 THEN
            RETURN;
        END IF;
        v_verification_epoch:=verification_row.verification_epoch;
    ELSE
        RETURN;
    END IF;
    RETURN QUERY SELECT observation_row.producer_instance_id,
        observation_row.source_scope_id,observation_row.source_generation_id,
        observation_row.registry,observation_row.repository,
        observation_row.runtime_image_reference,observation_row.runtime_digest,
        observation_row.runtime_digest_kind,observation_row.payload_sha256,
        encode(pg_catalog.sha256(pg_catalog.convert_to(v_domain::text,'UTF8')),'hex'),
        v_domain,grant_row.principal_oid,active_row.activation_epoch,
        grant_row.grant_epoch,v_source_epoch,v_tenant_epoch,
        v_workspace_epoch,v_scope_grant_epoch,v_scanner_epoch,
        p_role_revision,p_database_identity,v_verification_epoch;
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.validate_scanner_source_admission_v2(
    BIGINT,TEXT,TEXT[],JSONB,TEXT,TEXT,TEXT,TEXT,TEXT,TEXT,TEXT,TEXT,
    TEXT[],BIGINT,UUID) FROM PUBLIC;

-- Decouples scanner_image_target_attempts status transitions from the legacy
-- workflow_work_items trigger (240a) under split claim-plane deployments.
CREATE OR REPLACE FUNCTION eshu_security.record_scanner_attempt_status_v1(
    p_work_item_id TEXT,p_status TEXT,p_observed_at TIMESTAMPTZ,
    p_role_revision BIGINT,p_database_identity UUID)
RETURNS BOOLEAN LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_principal OID;
    v_target_scope TEXT;
    v_observed TIMESTAMPTZ := COALESCE(p_observed_at,clock_timestamp());
BEGIN
    IF COALESCE(p_work_item_id,'')=''
       OR p_status NOT IN ('pending','claimed','completed','failed_terminal','expired') THEN
        RAISE EXCEPTION 'scanner attempt status input invalid';
    END IF;
    BEGIN
        v_principal := eshu_security.assert_protected_capability_v1(
            p_role_revision,p_database_identity,'authority-control');
    EXCEPTION WHEN OTHERS THEN
        v_principal := eshu_security.assert_protected_capability_v1(
            p_role_revision,p_database_identity,'runtime-writer');
    END;
    IF v_principal IS NULL THEN
        RAISE EXCEPTION 'scanner attempt status principal denied';
    END IF;
    UPDATE public.scanner_image_target_attempts
    SET status=p_status,
        finished_at=CASE WHEN p_status IN ('completed','failed_terminal','expired')
                         THEN v_observed ELSE NULL END
    WHERE work_item_id=p_work_item_id
    RETURNING scan_scope_id INTO v_target_scope;
    IF NOT FOUND THEN
        RETURN FALSE;
    END IF;
    IF p_status='completed' AND v_target_scope IS NOT NULL THEN
        UPDATE public.scanner_image_targets
        SET completed_at=v_observed
        WHERE scan_scope_id=v_target_scope AND completed_at IS NULL;
    END IF;
    RETURN TRUE;
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.record_scanner_attempt_status_v1(
    TEXT,TEXT,TIMESTAMPTZ,BIGINT,UUID) FROM PUBLIC;

-- Upgrade-safe grant backfill for already-contracted active roles so
-- assert_protected_capability_v1 keeps passing without an out-of-band role
-- policy reinstall.
DO $$
DECLARE
    state_row eshu_security.role_policy_state%ROWTYPE;
    contract_row RECORD;
BEGIN
    SELECT * INTO state_row FROM eshu_security.role_policy_state WHERE singleton;
    IF NOT FOUND OR NOT state_row.active THEN
        RETURN;
    END IF;
    FOR contract_row IN
        SELECT DISTINCT r.rolname, c.profile
        FROM eshu_security.role_contracts AS c
        JOIN pg_catalog.pg_roles AS r ON r.oid=c.session_role_oid
        WHERE c.policy_revision=state_row.policy_revision
          AND c.enabled
          AND c.profile IN ('authority-control','runtime-writer')
    LOOP
        IF contract_row.profile='authority-control' THEN
            EXECUTE format(
                'GRANT EXECUTE ON FUNCTION eshu_security.validate_scanner_source_admission_v2(bigint,text,text[],jsonb,text,text,text,text,text,text,text,text,text[],bigint,uuid) TO %I',
                contract_row.rolname);
        END IF;
        EXECUTE format(
            'GRANT EXECUTE ON FUNCTION eshu_security.record_scanner_attempt_status_v1(text,text,timestamp with time zone,bigint,uuid) TO %I',
            contract_row.rolname);
    END LOOP;
END;
$$;
