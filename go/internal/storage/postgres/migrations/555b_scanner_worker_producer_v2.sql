-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #13319: split claim-plane (ADR-0001) producer staging and worker target
-- lookup / scan-result receipt entrypoints. Under workflow.v1,
-- collector_instances and workflow_* tables live in eshu-workflow's database
-- rather than core Postgres, so:
--   - Producer start/publish v2 verify instance active state against
--     public.scanner_authority_epochs (synced monotonically from workflow.v1
--     ListCollectorInstances by eshu-derived-planner) instead of
--     public.collector_instances. stage_running_image_page_v1 (247a) already
--     reads zero collector_instances or workflow_* rows.
--   - Worker authorize_scanner_attempt_v2 verifies every core source, grant,
--     manifest verification, hosted tenant/workspace/scope_grant, monotonic
--     authority epoch, role policy, and workflow.v1-sourced registry_domains
--     config hash without joining collector_instances, workflow_work_items,
--     workflow_claims, or workflow_runs.
--   - Worker record_scanner_scan_result_v1 re-proves live authority via
--     authorize_scanner_attempt_v2, writes the immutable
--     scanner_image_scan_results receipt, and marks the attempt completed via
--     record_scanner_attempt_status_v1 in one transaction.
--
-- Pure functions + role_acl_inventory DML + upgrade-safe EXECUTE backfill
-- (zero table-locking DDL per #7961; shipped migrations 001..554b untouched
-- per #7002).
--
-- Rollback: pre-555 binaries never invoke these four functions. Dropping them
-- and their role_acl_inventory rows after rolling back binaries restores
-- pre-555 state.

INSERT INTO eshu_security.role_acl_inventory
    (inventory_version,profile,object_kind,object_identity,privilege_name,required)
SELECT 1,p.profile,'function',f.object_identity,'EXECUTE',
       p.profile='schema-bootstrap' OR
       (p.profile='typed-source-producer' AND f.capability='producer') OR
       (p.profile='runtime-writer' AND f.capability='worker')
FROM (VALUES ('runtime-writer'),('runtime-reader'),('authority-control'),
             ('typed-source-producer'),('schema-bootstrap')) AS p(profile)
CROSS JOIN (VALUES
    ('eshu_security.start_running_image_collection_v2(text,text,text,text,text,timestamp with time zone,timestamp with time zone,text,integer,bigint,uuid)','producer'),
    ('eshu_security.publish_running_image_generation_v2(text,text,text,bigint,integer,integer,text,bigint,uuid)','producer'),
    ('eshu_security.authorize_scanner_attempt_v2(text,text,text,text,jsonb,text,text,text,text,text,bigint,text)','worker'),
    ('eshu_security.record_scanner_scan_result_v1(text,text,text,text,text,jsonb,text,text,text,text,text,bigint,text)','worker')
) AS f(object_identity,capability)
ON CONFLICT (inventory_version,profile,object_kind,object_identity,privilege_name)
DO NOTHING;

-- Split claim-plane replacement for start_running_image_collection_v1 (246a).
-- Verifies producer instance active state via scanner_authority_epochs instead
-- of public.collector_instances.
CREATE OR REPLACE FUNCTION eshu_security.start_running_image_collection_v2(
    producer_instance_id TEXT, source_scope_id TEXT,
    fresh_generation_id TEXT, producer_class TEXT,
    observation_class TEXT, observed_from TIMESTAMPTZ,
    observed_through TIMESTAMPTZ, consistency_class TEXT,
    lease_seconds INTEGER, expected_policy_revision BIGINT,
    expected_database_identity UUID)
RETURNS BIGINT LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_principal_oid OID;
    grant_row public.scanner_running_image_producer_grants%ROWTYPE;
    fence BIGINT;
BEGIN
    v_principal_oid := eshu_security.assert_protected_capability_v1(
        expected_policy_revision,expected_database_identity,
        'typed-source-producer');
    IF producer_instance_id IS NULL OR producer_instance_id=''
       OR source_scope_id IS NULL OR source_scope_id=''
       OR fresh_generation_id IS NULL OR fresh_generation_id=''
       OR length(fresh_generation_id)>4096
       OR observed_from IS NULL OR observed_through IS NULL
       OR observed_through<observed_from
       OR consistency_class NOT IN ('observed_interval','provider_point')
       OR lease_seconds NOT BETWEEN 1 AND 3600
       OR NOT ((producer_class IN ('kubernetes_pod','ecs_task')
                AND observation_class='running_container')
            OR (producer_class='lambda_function'
                AND observation_class='active_deployment')) THEN
        RAISE EXCEPTION 'running-image collection claim invalid';
    END IF;
    SELECT * INTO grant_row
    FROM public.scanner_running_image_producer_grants AS allowed
    WHERE allowed.principal_oid=v_principal_oid
      AND allowed.producer_instance_id=start_running_image_collection_v2.producer_instance_id
      AND allowed.source_scope_id=start_running_image_collection_v2.source_scope_id
      AND allowed.producer_class=start_running_image_collection_v2.producer_class
      AND allowed.observation_class=start_running_image_collection_v2.observation_class
      AND allowed.contract_version=1 AND allowed.active
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image producer grant absent';
    END IF;
    PERFORM 1 FROM public.scanner_authority_epochs AS epoch
    WHERE epoch.authority_kind='collector_instance'
      AND epoch.authority_key=pg_catalog.jsonb_build_array(producer_instance_id)::text
      AND epoch.active
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image collector instance inactive';
    END IF;
    fence := pg_catalog.nextval('public.scanner_authority_epoch_seq');
    INSERT INTO public.scanner_running_image_scope_claims
      (producer_instance_id,source_scope_id,source_generation_id,
       principal_oid,collection_fence,lease_expires_at)
    VALUES (producer_instance_id,source_scope_id,fresh_generation_id,
            v_principal_oid,fence,
            clock_timestamp()+make_interval(secs=>lease_seconds))
    ON CONFLICT ON CONSTRAINT scanner_running_image_scope_claims_pkey DO UPDATE
      SET source_generation_id=EXCLUDED.source_generation_id,
          principal_oid=EXCLUDED.principal_oid,
          collection_fence=EXCLUDED.collection_fence,
          lease_expires_at=EXCLUDED.lease_expires_at;
    INSERT INTO public.scanner_running_image_generations
      (producer_instance_id,source_scope_id,source_generation_id,
       principal_oid,collection_fence,producer_grant_epoch,producer_class,
       observation_class,status,observed_from,observed_through,
       consistency_class)
    VALUES (producer_instance_id,source_scope_id,fresh_generation_id,
            v_principal_oid,fence,
            grant_row.grant_epoch,producer_class,
            observation_class,
            'staging',observed_from,observed_through,consistency_class);
    RETURN fence;
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.start_running_image_collection_v2(
    TEXT,TEXT,TEXT,TEXT,TEXT,TIMESTAMPTZ,TIMESTAMPTZ,TEXT,INTEGER,BIGINT,UUID)
    FROM PUBLIC;

-- Split claim-plane replacement for publish_running_image_generation_v1 (248).
-- Verifies producer instance active state via scanner_authority_epochs instead
-- of public.collector_instances.
CREATE OR REPLACE FUNCTION eshu_security.publish_running_image_generation_v2(
    p_instance TEXT,p_scope TEXT,p_generation TEXT,p_fence BIGINT,
    p_expected_pages INTEGER,p_expected_slots INTEGER,
    p_manifest_sha256 TEXT,p_policy_revision BIGINT,
    p_database_identity UUID)
RETURNS BIGINT LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_principal_oid OID;
    grant_row public.scanner_running_image_producer_grants%ROWTYPE;
    claim_row public.scanner_running_image_scope_claims%ROWTYPE;
    generation_row public.scanner_running_image_generations%ROWTYPE;
    actual_pages INTEGER;
    actual_slots INTEGER;
    terminal_pages INTEGER;
    last_page_index INTEGER;
    actual_manifest_sha256 TEXT;
    new_epoch BIGINT;
BEGIN
    v_principal_oid := eshu_security.assert_protected_capability_v1(
        p_policy_revision,p_database_identity,'typed-source-producer');
    IF p_expected_pages NOT BETWEEN 1 AND 100001
       OR p_expected_slots NOT BETWEEN 0 AND 25600256
       OR p_manifest_sha256 !~ '^[0-9a-f]{64}$'
       OR p_fence<=0 THEN
        RAISE EXCEPTION 'running-image publication input invalid';
    END IF;
    SELECT * INTO grant_row
    FROM public.scanner_running_image_producer_grants AS allowed
    WHERE allowed.principal_oid=v_principal_oid
      AND allowed.producer_instance_id=p_instance
      AND allowed.source_scope_id=p_scope
      AND allowed.contract_version=1 AND allowed.active
      AND allowed.producer_class=(SELECT generation.producer_class
          FROM public.scanner_running_image_generations AS generation
          WHERE generation.producer_instance_id=p_instance
            AND generation.source_scope_id=p_scope
            AND generation.source_generation_id=p_generation)
      AND allowed.observation_class=(SELECT generation.observation_class
          FROM public.scanner_running_image_generations AS generation
          WHERE generation.producer_instance_id=p_instance
            AND generation.source_scope_id=p_scope
            AND generation.source_generation_id=p_generation)
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image publication producer grant absent';
    END IF;
    SELECT * INTO claim_row
    FROM public.scanner_running_image_scope_claims AS claim
    WHERE claim.producer_instance_id=p_instance
      AND claim.source_scope_id=p_scope
      AND claim.source_generation_id=p_generation
      AND claim.principal_oid=v_principal_oid
      AND claim.collection_fence=p_fence
      AND claim.lease_expires_at>clock_timestamp()
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image publication collection claim stale';
    END IF;
    SELECT * INTO generation_row
    FROM public.scanner_running_image_generations AS generation
    WHERE generation.producer_instance_id=p_instance
      AND generation.source_scope_id=p_scope
      AND generation.source_generation_id=p_generation
      AND generation.principal_oid=v_principal_oid
      AND generation.collection_fence=p_fence
      AND generation.producer_grant_epoch=grant_row.grant_epoch
      AND generation.producer_class=grant_row.producer_class
      AND generation.observation_class=grant_row.observation_class
      AND generation.status='staging'
    FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image publication generation stale';
    END IF;
    PERFORM 1 FROM public.scanner_authority_epochs AS epoch
    WHERE epoch.authority_kind='collector_instance'
      AND epoch.authority_key=pg_catalog.jsonb_build_array(p_instance)::text
      AND epoch.active
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'running-image publication collector inactive';
    END IF;
    SELECT count(*),count(*) FILTER (WHERE terminal),max(page_index),
           encode(pg_catalog.sha256(pg_catalog.convert_to(
             COALESCE(string_agg(page_index::text||':'||request_sha256,','
                                 ORDER BY page_index),''),'UTF8')),'hex')
      INTO actual_pages,terminal_pages,last_page_index,actual_manifest_sha256
    FROM public.scanner_running_image_page_receipts
    WHERE producer_instance_id=p_instance AND source_scope_id=p_scope
      AND source_generation_id=p_generation;
    SELECT count(*) INTO actual_slots
    FROM public.scanner_running_image_observations
    WHERE producer_instance_id=p_instance AND source_scope_id=p_scope
      AND source_generation_id=p_generation;
    IF actual_pages<>p_expected_pages OR actual_slots<>p_expected_slots
       OR terminal_pages<>1 OR last_page_index<>p_expected_pages-1
       OR actual_manifest_sha256<>p_manifest_sha256
       OR EXISTS (
           SELECT 1 FROM public.scanner_running_image_page_receipts AS page
           WHERE page.producer_instance_id=p_instance
             AND page.source_scope_id=p_scope
             AND page.source_generation_id=p_generation
             AND (page.page_index>=p_expected_pages
               OR (page.terminal AND page.page_index<>p_expected_pages-1)
               OR (page.page_index<p_expected_pages-1 AND NOT EXISTS (
                   SELECT 1 FROM public.scanner_running_image_page_receipts AS next_page
                   WHERE next_page.producer_instance_id=p_instance
                     AND next_page.source_scope_id=p_scope
                     AND next_page.source_generation_id=p_generation
                     AND next_page.page_index=page.page_index+1
                     AND next_page.start_token_sha256=page.next_token_sha256)))) THEN
        RAISE EXCEPTION 'running-image publication snapshot incomplete';
    END IF;
    new_epoch := pg_catalog.nextval('public.scanner_authority_epoch_seq');
    UPDATE public.scanner_running_image_generations
    SET status='published',expected_pages=p_expected_pages,
        expected_slots=p_expected_slots,manifest_sha256=p_manifest_sha256,
        publication_epoch=new_epoch
    WHERE producer_instance_id=p_instance AND source_scope_id=p_scope
      AND source_generation_id=p_generation;
    INSERT INTO public.scanner_running_image_active_scopes
      (producer_instance_id,source_scope_id,published_generation_id,
       activation_epoch,active,published_at)
    VALUES (p_instance,p_scope,p_generation,new_epoch,TRUE,clock_timestamp())
    ON CONFLICT (producer_instance_id,source_scope_id) DO UPDATE
      SET published_generation_id=EXCLUDED.published_generation_id,
          activation_epoch=EXCLUDED.activation_epoch,
          active=TRUE,published_at=EXCLUDED.published_at;
    INSERT INTO public.scanner_running_image_activation_outbox
      (producer_instance_id,source_scope_id,activation_epoch,
       published_generation_id)
    VALUES (p_instance,p_scope,new_epoch,p_generation);
    RETURN new_epoch;
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.publish_running_image_generation_v2(
    TEXT,TEXT,TEXT,BIGINT,INTEGER,INTEGER,TEXT,BIGINT,UUID) FROM PUBLIC;

-- Split claim-plane replacement for authorize_scanner_attempt_v1 (250) and
-- GetScannerImageTarget. Re-proves every core witness, monotonic authority
-- epoch, and workflow.v1-sourced registry_domains config hash without joining
-- collector_instances, workflow_work_items, workflow_claims, or workflow_runs.
-- All authority denials raise SQLSTATE 28000 so callers classify them as
-- ErrTargetNotAuthorized.
CREATE OR REPLACE FUNCTION eshu_security.authorize_scanner_attempt_v2(
    p_work_item_id TEXT,p_scan_scope_id TEXT,p_scan_generation_id TEXT,
    p_scanner_instance_id TEXT,p_scanner_registry_domains JSONB,
    p_tenant_id TEXT,p_workspace_id TEXT,p_subject_class TEXT,
    p_policy_revision_hash TEXT,p_claim_id TEXT,p_fencing_token BIGINT,
    p_owner_id TEXT)
RETURNS TABLE (
    scan_scope_id TEXT,scan_generation_id TEXT,binding_id TEXT,
    work_item_id TEXT,claim_id TEXT,claim_fencing_token BIGINT,
    claim_owner_id TEXT,authorization_namespace TEXT,
    tenant_id TEXT,workspace_id TEXT,subject_class TEXT,
    policy_revision_hash TEXT,authorization_domain TEXT,
    manifest_digest TEXT,canonical_observation_id BIGINT,
    source_collector_instance_id TEXT,source_scope_id TEXT,
    source_generation_id TEXT,registry TEXT,repository TEXT,
    runtime_digest TEXT,runtime_digest_kind TEXT,
    runtime_image_reference TEXT,manifest_verification_id TEXT,
    scanner_collector_instance_id TEXT,domain_config JSONB,
    authority_vector JSONB)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    policy_row eshu_security.role_policy_state%ROWTYPE;
    binding_row public.scanner_image_target_sources%ROWTYPE;
    target_row public.scanner_image_targets%ROWTYPE;
    attempt_row public.scanner_image_target_attempts%ROWTYPE;
    observation_row public.scanner_running_image_observations%ROWTYPE;
    generation_row public.scanner_running_image_generations%ROWTYPE;
    active_row public.scanner_running_image_active_scopes%ROWTYPE;
    grant_row public.scanner_running_image_producer_grants%ROWTYPE;
    tenant_row public.tenants%ROWTYPE;
    workspace_row public.workspaces%ROWTYPE;
    scope_grant_row public.tenant_scope_grants%ROWTYPE;
    epoch_row public.scanner_authority_epochs%ROWTYPE;
    session_oid OID;
    source_instance_epoch BIGINT;
    scanner_instance_epoch BIGINT;
    tenant_epoch BIGINT := 0;
    workspace_epoch BIGINT := 0;
    scope_grant_epoch BIGINT := 0;
    v_instance_id TEXT;
    domain_count INTEGER;
    domain_hash TEXT;
    domain_value JSONB;
BEGIN
    IF COALESCE(p_work_item_id,'')='' OR COALESCE(p_scan_scope_id,'')=''
       OR COALESCE(p_scan_generation_id,'')=''
       OR COALESCE(p_scanner_instance_id,'')=''
       OR COALESCE(p_claim_id,'')='' OR p_fencing_token IS NULL
       OR p_fencing_token<=0 OR COALESCE(p_owner_id,'')=''
       OR p_scanner_registry_domains IS NULL
       OR jsonb_typeof(p_scanner_registry_domains)<>'array' THEN
        RAISE EXCEPTION 'scanner attempt input invalid' USING ERRCODE='28000';
    END IF;
    SELECT * INTO policy_row FROM eshu_security.role_policy_state
    WHERE singleton;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt role policy absent' USING ERRCODE='28000';
    END IF;
    session_oid := eshu_security.assert_protected_capability_v1(
        policy_row.policy_revision,policy_row.database_identity,'runtime-writer');
    IF NOT EXISTS (SELECT 1 FROM eshu_security.role_contracts AS contract
                   WHERE contract.policy_revision=policy_row.policy_revision
                     AND contract.session_role_oid=session_oid
                     AND contract.workload_class='scanner-worker'
                     AND contract.connection_route='writer'
                     AND contract.enabled) THEN
        RAISE EXCEPTION 'scanner attempt principal is not scanner-worker' USING ERRCODE='28000';
    END IF;
    SELECT * INTO attempt_row
    FROM public.scanner_image_target_attempts AS attempt
    WHERE attempt.work_item_id=p_work_item_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt absent' USING ERRCODE='28000';
    END IF;
    IF attempt_row.status IN ('completed','failed_terminal','expired') THEN
        RAISE EXCEPTION 'scanner attempt already terminal' USING ERRCODE='28000';
    END IF;
    IF COALESCE(attempt_row.scan_generation_id,'')=''
       OR attempt_row.scan_generation_id<>p_scan_generation_id THEN
        RAISE EXCEPTION 'scanner attempt generation mismatch' USING ERRCODE='28000';
    END IF;
    SELECT * INTO binding_row
    FROM public.scanner_image_target_sources AS source
    WHERE source.binding_id=attempt_row.binding_id
      AND source.scan_scope_id=attempt_row.scan_scope_id;
    IF NOT FOUND OR binding_row.canonical_observation_id IS NULL
       OR binding_row.pinned_producer_principal_oid IS NULL THEN
        RAISE EXCEPTION 'scanner attempt has no canonical source binding' USING ERRCODE='28000';
    END IF;
    SELECT * INTO target_row FROM public.scanner_image_targets AS target
    WHERE target.scan_scope_id=binding_row.scan_scope_id;
    SELECT * INTO observation_row
    FROM public.scanner_running_image_observations
    WHERE observation_id=binding_row.canonical_observation_id;
    IF target_row.scan_scope_id IS NULL OR observation_row.observation_id IS NULL THEN
        RAISE EXCEPTION 'scanner attempt target or observation absent' USING ERRCODE='28000';
    END IF;
    IF target_row.scan_scope_id<>p_scan_scope_id
       OR binding_row.scanner_collector_instance_id<>p_scanner_instance_id
       OR target_row.tenant_id<>COALESCE(p_tenant_id,'')
       OR target_row.workspace_id<>COALESCE(p_workspace_id,'')
       OR target_row.subject_class<>COALESCE(p_subject_class,'')
       OR binding_row.policy_revision_hash<>COALESCE(p_policy_revision_hash,'') THEN
        RAISE EXCEPTION 'scanner attempt claim boundary mismatch' USING ERRCODE='28000';
    END IF;
    SELECT * INTO grant_row
    FROM public.scanner_running_image_producer_grants AS allowed
    WHERE allowed.principal_oid=binding_row.pinned_producer_principal_oid
      AND allowed.producer_instance_id=observation_row.producer_instance_id
      AND allowed.source_scope_id=observation_row.source_scope_id
      AND allowed.producer_class=observation_row.producer_class
      AND allowed.observation_class=observation_row.observation_class
      AND allowed.grant_epoch=binding_row.pinned_producer_grant_epoch
      AND allowed.active FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt producer grant revoked' USING ERRCODE='28000';
    END IF;
    SELECT * INTO generation_row
    FROM public.scanner_running_image_generations AS generation
    WHERE generation.producer_instance_id=observation_row.producer_instance_id
      AND generation.source_scope_id=observation_row.source_scope_id
      AND generation.source_generation_id=observation_row.source_generation_id
      AND generation.principal_oid=grant_row.principal_oid
      AND generation.producer_grant_epoch=grant_row.grant_epoch
      AND generation.status='published' FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt source generation not published' USING ERRCODE='28000';
    END IF;
    SELECT * INTO observation_row
    FROM public.scanner_running_image_observations AS observation
    WHERE observation.observation_id=binding_row.canonical_observation_id
      AND observation.producer_instance_id=binding_row.source_collector_instance_id
      AND observation.source_scope_id=binding_row.source_scope_id
      AND observation.source_generation_id=binding_row.source_generation_id
      AND observation.registry=binding_row.registry
      AND observation.repository=binding_row.repository
      AND observation.runtime_digest=binding_row.runtime_digest
      AND observation.runtime_digest_kind=binding_row.runtime_digest_kind
      AND observation.runtime_image_reference=binding_row.runtime_image_reference
    FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt observation binding mismatch' USING ERRCODE='28000';
    END IF;
    SELECT * INTO active_row
    FROM public.scanner_running_image_active_scopes AS active_source
    WHERE active_source.producer_instance_id=observation_row.producer_instance_id
      AND active_source.source_scope_id=observation_row.source_scope_id
      AND active_source.published_generation_id=observation_row.source_generation_id
      AND active_source.activation_epoch=binding_row.pinned_source_activation_epoch
      AND active_source.active FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt source activation revoked' USING ERRCODE='28000';
    END IF;
    IF binding_row.runtime_digest_kind='manifest' THEN
        IF binding_row.runtime_digest<>target_row.manifest_digest THEN
            RAISE EXCEPTION 'scanner attempt manifest digest mismatch' USING ERRCODE='28000';
        END IF;
    ELSIF binding_row.runtime_digest_kind='config' THEN
        PERFORM 1
        FROM public.scanner_running_image_manifest_verifications AS verified
        WHERE verified.verification_id=binding_row.manifest_verification_id
          AND verified.verification_epoch=binding_row.pinned_manifest_verification_epoch
          AND verified.observation_id=observation_row.observation_id
          AND verified.registry=observation_row.registry
          AND verified.repository=observation_row.repository
          AND verified.config_digest=observation_row.runtime_digest
          AND verified.manifest_digest=target_row.manifest_digest FOR SHARE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'scanner attempt manifest mapping unverified' USING ERRCODE='28000';
        END IF;
    ELSE
        RAISE EXCEPTION 'scanner attempt runtime digest kind unsupported' USING ERRCODE='28000';
    END IF;
    IF target_row.authorization_namespace='hosted' THEN
        SELECT tenant.* INTO tenant_row FROM public.tenants AS tenant
        WHERE tenant.tenant_id=target_row.tenant_id AND tenant.status='active'
          AND tenant.tombstoned_at IS NULL
          AND tenant.policy_revision_hash=binding_row.policy_revision_hash FOR SHARE;
        IF NOT FOUND THEN RAISE EXCEPTION 'scanner attempt tenant inactive' USING ERRCODE='28000'; END IF;
        SELECT ep.* INTO epoch_row FROM public.scanner_authority_epochs AS ep
        WHERE ep.authority_kind='tenant'
          AND ep.authority_key=pg_catalog.jsonb_build_array(target_row.tenant_id)::text
          AND ep.active FOR SHARE;
        IF NOT FOUND OR epoch_row.authority_epoch<>binding_row.pinned_tenant_epoch THEN
            RAISE EXCEPTION 'scanner attempt tenant epoch changed' USING ERRCODE='28000';
        END IF;
        tenant_epoch := epoch_row.authority_epoch;
        SELECT workspace.* INTO workspace_row FROM public.workspaces AS workspace
        WHERE workspace.tenant_id=target_row.tenant_id
          AND workspace.workspace_id=target_row.workspace_id AND workspace.status='active'
          AND workspace.tombstoned_at IS NULL
          AND workspace.policy_revision_hash=binding_row.policy_revision_hash FOR SHARE;
        IF NOT FOUND THEN RAISE EXCEPTION 'scanner attempt workspace inactive' USING ERRCODE='28000'; END IF;
        SELECT ep.* INTO epoch_row FROM public.scanner_authority_epochs AS ep
        WHERE ep.authority_kind='workspace'
          AND ep.authority_key=pg_catalog.jsonb_build_array(target_row.tenant_id,
                            target_row.workspace_id)::text
          AND ep.active FOR SHARE;
        IF NOT FOUND OR epoch_row.authority_epoch<>binding_row.pinned_workspace_epoch THEN
            RAISE EXCEPTION 'scanner attempt workspace epoch changed' USING ERRCODE='28000';
        END IF;
        workspace_epoch := epoch_row.authority_epoch;
        SELECT scope_grant.* INTO scope_grant_row FROM public.tenant_scope_grants AS scope_grant
        WHERE scope_grant.tenant_id=target_row.tenant_id
          AND scope_grant.workspace_id=target_row.workspace_id
          AND scope_grant.scope_id=binding_row.source_scope_id
          AND scope_grant.subject_class=target_row.subject_class
          AND scope_grant.policy_revision_hash=binding_row.policy_revision_hash
          AND scope_grant.tombstoned_at IS NULL AND scope_grant.effective_at<=clock_timestamp()
          AND (scope_grant.expires_at IS NULL OR scope_grant.expires_at>clock_timestamp()) FOR SHARE;
        IF NOT FOUND THEN RAISE EXCEPTION 'scanner attempt scope grant revoked' USING ERRCODE='28000'; END IF;
        SELECT ep.* INTO epoch_row FROM public.scanner_authority_epochs AS ep
        WHERE ep.authority_kind='scope_grant'
          AND ep.authority_key=pg_catalog.jsonb_build_array(target_row.tenant_id,
               target_row.workspace_id,binding_row.source_scope_id,
               target_row.subject_class)::text AND ep.active FOR SHARE;
        IF NOT FOUND OR epoch_row.authority_epoch<>binding_row.pinned_scope_grant_epoch THEN
            RAISE EXCEPTION 'scanner attempt scope grant epoch changed' USING ERRCODE='28000';
        END IF;
        scope_grant_epoch := epoch_row.authority_epoch;
    ELSIF target_row.authorization_namespace<>'local'
       OR target_row.tenant_id<>'' OR target_row.workspace_id<>''
       OR target_row.subject_class<>'' THEN
        RAISE EXCEPTION 'scanner attempt namespace invalid' USING ERRCODE='28000';
    END IF;
    FOR v_instance_id IN
        SELECT DISTINCT value FROM unnest(ARRAY[
            binding_row.source_collector_instance_id,
            binding_row.scanner_collector_instance_id]) AS ids(value)
        ORDER BY value
    LOOP
        SELECT ep.* INTO epoch_row FROM public.scanner_authority_epochs AS ep
        WHERE ep.authority_kind='collector_instance'
          AND ep.authority_key=pg_catalog.jsonb_build_array(v_instance_id)::text
          AND ep.active FOR SHARE;
        IF NOT FOUND THEN RAISE EXCEPTION 'scanner attempt instance epoch absent' USING ERRCODE='28000'; END IF;
        IF v_instance_id=binding_row.source_collector_instance_id THEN
            source_instance_epoch := epoch_row.authority_epoch;
        END IF;
        IF v_instance_id=binding_row.scanner_collector_instance_id THEN
            scanner_instance_epoch := epoch_row.authority_epoch;
        END IF;
    END LOOP;
    IF source_instance_epoch<>binding_row.pinned_source_instance_epoch
       OR scanner_instance_epoch<>binding_row.pinned_registry_epoch
       OR binding_row.source_collector_instance_id<>observation_row.producer_instance_id THEN
        RAISE EXCEPTION 'scanner attempt collector epoch changed' USING ERRCODE='28000';
    END IF;
    SELECT count(*),
           min(encode(pg_catalog.sha256(pg_catalog.convert_to(domain.value::text,'UTF8')),'hex')),
           min(domain.value::text)::jsonb
    INTO domain_count,domain_hash,domain_value
    FROM jsonb_array_elements(p_scanner_registry_domains) AS domain(value)
    WHERE domain.value->>'authorization_domain'=target_row.authorization_domain
      AND domain.value->>'registry'=binding_row.registry;
    IF domain_count<>1 OR domain_hash<>binding_row.registry_domain_config_sha256
       OR (SELECT count(*) FROM jsonb_array_elements(p_scanner_registry_domains) AS d(value)
           WHERE d.value->>'authorization_domain'=target_row.authorization_domain)<>1 THEN
        RAISE EXCEPTION 'scanner attempt registry authority changed' USING ERRCODE='28000';
    END IF;
    IF binding_row.pinned_role_policy_revision<>policy_row.policy_revision
       OR binding_row.pinned_database_identity<>policy_row.database_identity THEN
        RAISE EXCEPTION 'scanner attempt role policy changed' USING ERRCODE='28000';
    END IF;
    SELECT * INTO target_row FROM public.scanner_image_targets AS target
    WHERE target.scan_scope_id=binding_row.scan_scope_id FOR SHARE;
    SELECT * INTO binding_row FROM public.scanner_image_target_sources AS source
    WHERE source.binding_id=binding_row.binding_id FOR SHARE;
    SELECT * INTO attempt_row FROM public.scanner_image_target_attempts AS attempt
    WHERE attempt.work_item_id=p_work_item_id
      AND attempt.binding_id=binding_row.binding_id
      AND attempt.scan_scope_id=target_row.scan_scope_id
      AND attempt.scan_generation_id=p_scan_generation_id
      AND attempt.status NOT IN ('completed','failed_terminal','expired')
    FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'scanner attempt binding changed' USING ERRCODE='28000'; END IF;
    RETURN QUERY SELECT
        target_row.scan_scope_id,attempt_row.scan_generation_id,binding_row.binding_id,
        attempt_row.work_item_id,p_claim_id,p_fencing_token,p_owner_id,
        target_row.authorization_namespace,target_row.tenant_id,
        target_row.workspace_id,target_row.subject_class,
        binding_row.policy_revision_hash,target_row.authorization_domain,
        target_row.manifest_digest,binding_row.canonical_observation_id,
        binding_row.source_collector_instance_id,binding_row.source_scope_id,
        binding_row.source_generation_id,binding_row.registry,
        binding_row.repository,binding_row.runtime_digest,
        binding_row.runtime_digest_kind,binding_row.runtime_image_reference,
        COALESCE(binding_row.manifest_verification_id,''),
        binding_row.scanner_collector_instance_id,domain_value,
        jsonb_build_object(
            'source_activation_epoch',active_row.activation_epoch,
            'producer_grant_epoch',grant_row.grant_epoch,
            'source_instance_epoch',source_instance_epoch,
            'tenant_epoch',tenant_epoch,
            'workspace_epoch',workspace_epoch,
            'scope_grant_epoch',scope_grant_epoch,
            'registry_epoch',scanner_instance_epoch,
            'role_policy_revision',policy_row.policy_revision,
            'database_identity',policy_row.database_identity);
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.authorize_scanner_attempt_v2(
    TEXT,TEXT,TEXT,TEXT,JSONB,TEXT,TEXT,TEXT,TEXT,TEXT,BIGINT,TEXT) FROM PUBLIC;

-- Split claim-plane scan-result receipt writer. Re-proves live authority via
-- authorize_scanner_attempt_v2, inserts the immutable scanner_image_scan_results
-- receipt, and transitions the attempt to completed via
-- record_scanner_attempt_status_v1 in one transaction. Idempotent on duplicate
-- retry for the exact same claim identity.
CREATE OR REPLACE FUNCTION eshu_security.record_scanner_scan_result_v1(
    p_result_receipt_id TEXT,p_work_item_id TEXT,p_scan_scope_id TEXT,
    p_scan_generation_id TEXT,p_scanner_instance_id TEXT,
    p_scanner_registry_domains JSONB,p_tenant_id TEXT,p_workspace_id TEXT,
    p_subject_class TEXT,p_policy_revision_hash TEXT,
    p_claim_id TEXT,p_fencing_token BIGINT,p_owner_id TEXT)
RETURNS TEXT LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    policy_row eshu_security.role_policy_state%ROWTYPE;
    existing_row public.scanner_image_scan_results%ROWTYPE;
    session_oid OID;
    v_scan_scope_id TEXT;
    v_binding_id TEXT;
    v_authority_vector JSONB;
BEGIN
    IF COALESCE(p_result_receipt_id,'')='' THEN
        RAISE EXCEPTION 'scanner scan result receipt id invalid' USING ERRCODE='28000';
    END IF;
    SELECT * INTO policy_row FROM eshu_security.role_policy_state
    WHERE singleton;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'scanner attempt role policy absent' USING ERRCODE='28000';
    END IF;
    session_oid := eshu_security.assert_protected_capability_v1(
        policy_row.policy_revision,policy_row.database_identity,'runtime-writer');
    IF NOT EXISTS (SELECT 1 FROM eshu_security.role_contracts AS contract
                   WHERE contract.policy_revision=policy_row.policy_revision
                     AND contract.session_role_oid=session_oid
                     AND contract.workload_class='scanner-worker'
                     AND contract.connection_route='writer'
                     AND contract.enabled) THEN
        RAISE EXCEPTION 'scanner attempt principal is not scanner-worker' USING ERRCODE='28000';
    END IF;
    SELECT * INTO existing_row
    FROM public.scanner_image_scan_results AS res
    WHERE res.work_item_id=p_work_item_id FOR SHARE;
    IF FOUND THEN
        IF existing_row.result_receipt_id=p_result_receipt_id
           AND existing_row.scan_scope_id=p_scan_scope_id
           AND existing_row.scan_generation_id=p_scan_generation_id
           AND existing_row.claim_id=p_claim_id
           AND existing_row.claim_fencing_token=p_fencing_token
           AND existing_row.claim_owner_id=p_owner_id THEN
            RETURN existing_row.result_receipt_id;
        END IF;
        RAISE EXCEPTION 'scanner scan result conflict' USING ERRCODE='28000';
    END IF;
    SELECT auth.scan_scope_id,auth.binding_id,auth.authority_vector
      INTO v_scan_scope_id,v_binding_id,v_authority_vector
    FROM eshu_security.authorize_scanner_attempt_v2(
        p_work_item_id,p_scan_scope_id,p_scan_generation_id,
        p_scanner_instance_id,p_scanner_registry_domains,
        p_tenant_id,p_workspace_id,p_subject_class,
        p_policy_revision_hash,p_claim_id,p_fencing_token,p_owner_id) AS auth;
    INSERT INTO public.scanner_image_scan_results
      (result_receipt_id,work_item_id,binding_id,scan_scope_id,
       scan_generation_id,claim_id,claim_fencing_token,claim_owner_id,
       completed_authority_vector,completed_at)
    VALUES (p_result_receipt_id,p_work_item_id,v_binding_id,v_scan_scope_id,
            p_scan_generation_id,p_claim_id,p_fencing_token,p_owner_id,
            v_authority_vector,clock_timestamp());
    PERFORM eshu_security.record_scanner_attempt_status_v1(
        p_work_item_id,'completed',policy_row.policy_revision,
        policy_row.database_identity);
    RETURN p_result_receipt_id;
END;
$$;
REVOKE ALL ON FUNCTION eshu_security.record_scanner_scan_result_v1(
    TEXT,TEXT,TEXT,TEXT,TEXT,JSONB,TEXT,TEXT,TEXT,TEXT,TEXT,BIGINT,TEXT)
    FROM PUBLIC;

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
          AND c.profile IN ('typed-source-producer','runtime-writer')
    LOOP
        IF contract_row.profile='typed-source-producer' THEN
            EXECUTE format(
                'GRANT EXECUTE ON FUNCTION eshu_security.start_running_image_collection_v2(text,text,text,text,text,timestamp with time zone,timestamp with time zone,text,integer,bigint,uuid) TO %I',
                contract_row.rolname);
            EXECUTE format(
                'GRANT EXECUTE ON FUNCTION eshu_security.publish_running_image_generation_v2(text,text,text,bigint,integer,integer,text,bigint,uuid) TO %I',
                contract_row.rolname);
        ELSE
            EXECUTE format(
                'GRANT EXECUTE ON FUNCTION eshu_security.authorize_scanner_attempt_v2(text,text,text,text,jsonb,text,text,text,text,text,bigint,text) TO %I',
                contract_row.rolname);
            EXECUTE format(
                'GRANT EXECUTE ON FUNCTION eshu_security.record_scanner_scan_result_v1(text,text,text,text,text,jsonb,text,text,text,text,text,bigint,text) TO %I',
                contract_row.rolname);
        END IF;
    END LOOP;
END;
$$;
