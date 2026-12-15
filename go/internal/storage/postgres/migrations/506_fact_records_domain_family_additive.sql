-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11944 Stage 2B PR1: instantaneous additive domain_family metadata DDL on
-- fact_records plus the immutable fail-closed fact_domain_family(TEXT) SQL
-- resolver mirroring go/internal/facts/domain_family.go.
--
-- Locking & PreSync safety:
-- - Zero bulk UPDATE or table rewrite (metadata-only ADD COLUMN + NOT VALID
--   CHECK constraint). Safe on multi-hundred-GB / 45.7M-row fact_records.
-- - Pre-existing rows remain domain_family IS NULL and old binaries omitting
--   domain_family remain 100% compatible until online chunked backfill,
--   writer rollout, and composite-PK cutover follow in subsequent PRs.
-- - Every non-null write is checked fail-closed immediately; NULL, blank, or
--   unmapped fact_kind values raise SQLSTATE 22023 inside fact_domain_family().
-- - Re-applying this migration is idempotent.

CREATE OR REPLACE FUNCTION fact_domain_family(kind TEXT) RETURNS TEXT
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE AS $$
DECLARE
    trimmed TEXT;
BEGIN
    IF kind IS NULL THEN
        RAISE EXCEPTION 'unknown fact domain family: %', '<null>'
            USING ERRCODE = '22023';
    END IF;

    trimmed := btrim(kind, E' \t\n\r\f\v');
    IF trimmed = '' THEN
        RAISE EXCEPTION 'unknown fact domain family: %', COALESCE(kind, '<null>')
            USING ERRCODE = '22023';
    END IF;

    CASE trimmed
        -- code (21 kinds)
        WHEN
            'code_dataflow_function',
            'code_dataflow_scanned',
            'code_function_source',
            'code_function_summary',
            'code_interproc_evidence',
            'code_taint_evidence',
            'codeowners.ownership',
            'config_key_divergence',
            'content',
            'content_entity',
            'content_entityFact',
            'file',
            'fileFact',
            'parsed_file_data',
            'ref_overlay.branch_observation',
            'repository',
            'repositoryFact',
            'runtime_declaration.version',
            'semantic.code_hint',
            'shared_followup',
            'submodule.pin'
        THEN
            RETURN 'code';
        -- documentation (9 kinds)
        WHEN
            'documentation_claim_candidate',
            'documentation_document',
            'documentation_entity_mention',
            'documentation_evidence_packet',
            'documentation_finding',
            'documentation_link',
            'documentation_section',
            'documentation_source',
            'semantic.documentation_observation'
        THEN
            RETURN 'documentation';
        -- cloud_infra (58 kinds)
        WHEN
            'aws_dns_record',
            'aws_image_reference',
            'aws_relationship',
            'aws_resource',
            'aws_resource_policy_permission',
            'aws_security_group_rule',
            'aws_service_attempt',
            'aws_ssm_host_application',
            'aws_ssm_host_platform',
            'aws_tag_observation',
            'aws_warning',
            'azure_cloud_relationship',
            'azure_cloud_resource',
            'azure_collection_warning',
            'azure_dns_record',
            'azure_identity_observation',
            'azure_image_reference',
            'azure_resource_change',
            'azure_tag_observation',
            'cloud_resource_vulnerability_posture',
            'cloud_security_finding',
            'cloud_trusted_advisor_check',
            'cloud_trusted_advisor_resource',
            'cloudflare_access_app',
            'cloudflare_collection_warning',
            'cloudflare_dns_record',
            'cloudflare_edge_rule',
            'cloudflare_logpush_job',
            'cloudflare_waf_ruleset',
            'cloudflare_zero_trust_tunnel',
            'cloudflare_zone',
            'collector-aws-cloud.record',
            'collector-aws-cloud.snapshot',
            'collector-aws-cloud.warning',
            'crossplane_claim',
            'crossplane_claims',
            'crossplane_composition',
            'crossplane_compositions',
            'crossplane_resource',
            'crossplane_xrd',
            'crossplane_xrds',
            'ec2_instance_posture',
            'gcp_cloud_relationship',
            'gcp_cloud_resource',
            'gcp_collection_warning',
            'gcp_dns_record',
            'gcp_image_reference',
            'gcp_tag_observation',
            'rds_instance_posture',
            's3_bucket_posture',
            'terraform_state_candidate',
            'terraform_state_module',
            'terraform_state_output',
            'terraform_state_provider_binding',
            'terraform_state_resource',
            'terraform_state_snapshot',
            'terraform_state_tag_observation',
            'terraform_state_warning'
        THEN
            RETURN 'cloud_infra';
        -- identity_secrets (30 kinds)
        WHEN
            'aws_iam_access_analyzer_finding',
            'aws_iam_instance_profile',
            'aws_iam_permission',
            'aws_iam_permission_boundary',
            'aws_iam_permission_policy',
            'aws_iam_policy_attachment',
            'aws_iam_principal',
            'aws_iam_trust_policy',
            'eks_irsa_annotation',
            'eks_pod_identity_association',
            'gcp_iam_permission_policy',
            'gcp_iam_policy_observation',
            'gcp_iam_principal',
            'gcp_iam_trust_policy',
            'k8s_gcp_workload_identity_binding',
            'k8s_rbac_binding',
            'k8s_rbac_role',
            'k8s_service_account',
            'k8s_service_account_token_posture',
            'k8s_workload_identity_use',
            's3_external_principal_grant',
            'secrets_iam_coverage_warning',
            'vault_acl_policy',
            'vault_auth_mount',
            'vault_auth_role',
            'vault_identity_alias',
            'vault_identity_entity',
            'vault_identity_group',
            'vault_kv_metadata',
            'vault_secret_engine_mount'
        THEN
            RETURN 'identity_secrets';
        -- kubernetes_runtime (35 kinds)
        WHEN
            'ci.artifact',
            'ci.deployment_event',
            'ci.environment_observation',
            'ci.job',
            'ci.pipeline_definition',
            'ci.run',
            'ci.step',
            'ci.trigger_edge',
            'ci.warning',
            'ci.workflow_image_evidence',
            'kubernetes_live.config_map_metadata',
            'kubernetes_live.external_secret',
            'kubernetes_live.gateway_route',
            'kubernetes_live.gitops_application',
            'kubernetes_live.hpa',
            'kubernetes_live.ingress',
            'kubernetes_live.namespace',
            'kubernetes_live.network_policy',
            'kubernetes_live.node',
            'kubernetes_live.pdb',
            'kubernetes_live.persistent_volume',
            'kubernetes_live.persistent_volume_claim',
            'kubernetes_live.platform_resource',
            'kubernetes_live.pod_template',
            'kubernetes_live.relationship',
            'kubernetes_live.secret_metadata',
            'kubernetes_live.service',
            'kubernetes_live.warning',
            'oci_registry.image_descriptor',
            'oci_registry.image_index',
            'oci_registry.image_manifest',
            'oci_registry.image_referrer',
            'oci_registry.image_tag_observation',
            'oci_registry.repository',
            'oci_registry.warning'
        THEN
            RETURN 'kubernetes_runtime';
        -- supply_chain (35 kinds)
        WHEN
            'attestation.signature_verification',
            'attestation.slsa_provenance',
            'attestation.statement',
            'package_registry.package',
            'package_registry.package_artifact',
            'package_registry.package_dependency',
            'package_registry.package_version',
            'package_registry.registry_event',
            'package_registry.repository_hosting',
            'package_registry.source_hint',
            'package_registry.vulnerability_hint',
            'package_registry.warning',
            'sbom.component',
            'sbom.dependency_relationship',
            'sbom.document',
            'sbom.external_reference',
            'sbom.warning',
            'scanner_worker.analysis',
            'scanner_worker.warning',
            'security_alert.code_scanning_alert',
            'security_alert.repository_alert',
            'security_alert.secret_scanning_alert',
            'vulnerability.affected_package',
            'vulnerability.affected_product',
            'vulnerability.changed_name',
            'vulnerability.cve',
            'vulnerability.epss_score',
            'vulnerability.go_call_reachability',
            'vulnerability.go_module_evidence',
            'vulnerability.known_exploited',
            'vulnerability.os_package',
            'vulnerability.reference',
            'vulnerability.source_snapshot',
            'vulnerability.suppression',
            'vulnerability.warning'
        THEN
            RETURN 'supply_chain';
        -- operations (51 kinds)
        WHEN
            'change.record',
            'incident.alert',
            'incident.lifecycle_event',
            'incident.record',
            'incident_routing.applied_alert_route',
            'incident_routing.applied_pagerduty_resource',
            'incident_routing.coverage_warning',
            'incident_routing.observed_pagerduty_escalation_policy',
            'incident_routing.observed_pagerduty_integration',
            'incident_routing.observed_pagerduty_schedule',
            'incident_routing.observed_pagerduty_service',
            'incident_routing.observed_pagerduty_service_dependency',
            'observability.active_alert',
            'observability.applied_resource',
            'observability.applied_sync_state',
            'observability.contact_point',
            'observability.coverage_warning',
            'observability.declared_alert_rule',
            'observability.declared_dashboard',
            'observability.declared_datasource',
            'observability.declared_folder',
            'observability.declared_log_route',
            'observability.declared_metric_route',
            'observability.declared_metric_rule',
            'observability.declared_scrape_config',
            'observability.declared_trace_route',
            'observability.observed_dashboard',
            'observability.observed_log_signal',
            'observability.observed_rule',
            'observability.observed_target',
            'observability.observed_trace_signal',
            'observability.service_graph_edge',
            'observability.source_instance',
            'service_catalog.api_link',
            'service_catalog.dependency',
            'service_catalog.entity',
            'service_catalog.operational_link',
            'service_catalog.ownership',
            'service_catalog.repository_link',
            'service_catalog.scorecard_definition',
            'service_catalog.scorecard_result',
            'service_catalog.warning',
            'work_item.external_link',
            'work_item.field_metadata',
            'work_item.issue_type_metadata',
            'work_item.metadata_warning',
            'work_item.project_metadata',
            'work_item.record',
            'work_item.status_metadata',
            'work_item.transition',
            'work_item.workflow_metadata'
        THEN
            RETURN 'operations';
        -- reducer_derived (27 kinds)
        WHEN
            'reducer_aws_cloud_runtime_drift_finding',
            'reducer_ci_cd_run_correlation',
            'reducer_cloud_asset_resolution',
            'reducer_cloud_resource_identity',
            'reducer_code_drifted_finding',
            'reducer_container_image_identity',
            'reducer_eshu_search_document',
            'reducer_file_reachability_digest',
            'reducer_incident_repository_correlation',
            'reducer_kubernetes_correlation',
            'reducer_multi_cloud_runtime_drift_finding',
            'reducer_observability_coverage_correlation',
            'reducer_package_consumption_correlation',
            'reducer_package_ownership_correlation',
            'reducer_package_publication_correlation',
            'reducer_platform_materialization',
            'reducer_sbom_attestation_attachment',
            'reducer_secrets_iam_identity_trust_chain',
            'reducer_secrets_iam_posture_gap',
            'reducer_secrets_iam_privilege_posture_observation',
            'reducer_secrets_iam_secret_access_path',
            'reducer_secrets_iam_vault_cloud_bridge',
            'reducer_security_alert_reconciliation',
            'reducer_service_catalog_correlation',
            'reducer_supply_chain_impact_finding',
            'reducer_terraform_config_state_drift_finding',
            'reducer_workload_identity'
        THEN
            RETURN 'reducer_derived';
        ELSE
            RAISE EXCEPTION 'unknown fact domain family: %', COALESCE(kind, '<null>')
                USING ERRCODE = '22023';
    END CASE;
END;
$$;

ALTER TABLE fact_records
    ADD COLUMN IF NOT EXISTS domain_family TEXT;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'fact_records'::regclass
          AND conname = 'fact_records_domain_family_matches_kind_chk'
    ) THEN
        ALTER TABLE fact_records
            ADD CONSTRAINT fact_records_domain_family_matches_kind_chk
            CHECK (domain_family IS NULL OR domain_family = fact_domain_family(fact_kind))
            NOT VALID;
    END IF;
END $$;
