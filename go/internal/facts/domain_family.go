// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// DomainFamily identifies one immutable LIST-partition family for fact_records
// (#11944). Adding or changing a fact_kind's assigned family after release is
// forbidden without an explicit data migration, because partition routing
// depends deterministically on this mapping.
type DomainFamily string

const (
	// DomainFamilyCode owns git repository, file, content, parser dataflow,
	// ownership, config divergence, ref overlay, submodule, runtime
	// declaration, and semantic code-hint facts.
	DomainFamilyCode DomainFamily = "code"
	// DomainFamilyDocumentation owns documentation evidence and semantic
	// documentation observations.
	DomainFamilyDocumentation DomainFamily = "documentation"
	// DomainFamilyCloudInfra owns non-IAM AWS, Azure, non-IAM GCP,
	// Cloudflare, cloud security posture/findings, Terraform state, and legacy
	// Crossplane facts.
	DomainFamilyCloudInfra DomainFamily = "cloud_infra"
	// DomainFamilyIdentitySecrets owns AWS/GCP IAM, Kubernetes identity/RBAC,
	// EKS IRSA/Pod Identity, S3 external principal grants, secrets IAM, and
	// Vault facts.
	DomainFamilyIdentitySecrets DomainFamily = "identity_secrets"
	// DomainFamilyKubernetesRuntime owns live Kubernetes cluster, OCI
	// registry, and CI/CD run facts.
	DomainFamilyKubernetesRuntime DomainFamily = "kubernetes_runtime"
	// DomainFamilySupplyChain owns vulnerability intelligence, SBOM,
	// attestation, package registry, scanner worker, and provider security
	// alert facts.
	DomainFamilySupplyChain DomainFamily = "supply_chain"
	// DomainFamilyOperations owns incident, incident routing, change, work
	// item, observability, and service catalog facts.
	DomainFamilyOperations DomainFamily = "operations"
	// DomainFamilyReducerDerived owns reducer-materialized derived facts.
	DomainFamilyReducerDerived DomainFamily = "reducer_derived"
)

// ErrUnknownFactDomainFamily is returned by DomainFamilyForFactKind when a
// fact_kind is blank or has no registered domain-family assignment.
var ErrUnknownFactDomainFamily = errors.New("unknown fact domain family")

// domainFamilyTrimCutset is the exact byte set migration 506's
// fact_domain_family(TEXT) trims with btrim(kind, E' \t\n\r\f\v'). Go and SQL
// must trim identically: strings.TrimSpace would also strip wider Unicode
// spaces (U+0085 NEL, U+00A0 NBSP, U+2003 EM SPACE) that SQL keeps, so a kind
// wrapped in those would map in Go while SQL raises 22023.
const domainFamilyTrimCutset = " \t\n\r\f\v"

// DomainFamilyForFactKind returns the canonical immutable domain_family for
// kind. It fails closed with ErrUnknownFactDomainFamily for blank or unmapped
// kinds; there is no default partition family, so every persisted kind must
// belong to the closed mapping below.
func DomainFamilyForFactKind(kind string) (string, error) {
	trimmed := strings.Trim(kind, domainFamilyTrimCutset)
	if trimmed == "" {
		return "", fmt.Errorf("%w: blank fact kind", ErrUnknownFactDomainFamily)
	}
	family, ok := factKindDomainFamilies[trimmed]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownFactDomainFamily, trimmed)
	}
	return string(family), nil
}

// AllFactKindDomainFamilies returns a copy of the closed fact_kind to
// domain-family mapping. The copy is safe for callers that enumerate the
// contract (live Go/SQL parity proofs, writer binding): mutating the returned
// map never affects the package map or a later call.
func AllFactKindDomainFamilies() map[string]DomainFamily {
	return maps.Clone(factKindDomainFamilies)
}

// factKindDomainFamilies is the closed, deterministic mapping from every
// registered core fact_kind (fact_kind_registry.generated.go) and known legacy
// fact_kind to one of the 8 fixed DomainFamily partitions.
var factKindDomainFamilies = map[string]DomainFamily{
	// code (registered)
	"codeowners.ownership":           DomainFamilyCode,
	"config_key_divergence":          DomainFamilyCode,
	"file":                           DomainFamilyCode,
	"ref_overlay.branch_observation": DomainFamilyCode,
	"repository":                     DomainFamilyCode,
	"runtime_declaration.version":    DomainFamilyCode,
	"semantic.code_hint":             DomainFamilyCode,
	"submodule.pin":                  DomainFamilyCode,

	// code (legacy & unregistered parser/code-intelligence kinds)
	"fileFact":                DomainFamilyCode,
	"repositoryFact":          DomainFamilyCode,
	"content":                 DomainFamilyCode,
	"content_entity":          DomainFamilyCode,
	"content_entityFact":      DomainFamilyCode,
	"parsed_file_data":        DomainFamilyCode,
	"shared_followup":         DomainFamilyCode,
	"code_dataflow_scanned":   DomainFamilyCode,
	"code_dataflow_function":  DomainFamilyCode,
	"code_function_summary":   DomainFamilyCode,
	"code_function_source":    DomainFamilyCode,
	"code_taint_evidence":     DomainFamilyCode,
	"code_interproc_evidence": DomainFamilyCode,

	// documentation (registered)
	"documentation_claim_candidate":      DomainFamilyDocumentation,
	"documentation_document":             DomainFamilyDocumentation,
	"documentation_entity_mention":       DomainFamilyDocumentation,
	"documentation_evidence_packet":      DomainFamilyDocumentation,
	"documentation_finding":              DomainFamilyDocumentation,
	"documentation_link":                 DomainFamilyDocumentation,
	"documentation_section":              DomainFamilyDocumentation,
	"documentation_source":               DomainFamilyDocumentation,
	"semantic.documentation_observation": DomainFamilyDocumentation,

	// cloud_infra (registered: canonical cloud.*, non-IAM aws/gcp, azure, cloud_*, cloudflare_*, posture, terraform_state_*)
	"cloud.dns_record":                     DomainFamilyCloudInfra,
	"cloud.relationship":                   DomainFamilyCloudInfra,
	"cloud.resource":                       DomainFamilyCloudInfra,
	"cloud.tag_observation":                DomainFamilyCloudInfra,
	"cloud.warning":                        DomainFamilyCloudInfra,
	"aws_cloudtrail_activity_summary":      DomainFamilyCloudInfra,
	"aws_dns_record":                       DomainFamilyCloudInfra,
	"aws_image_reference":                  DomainFamilyCloudInfra,
	"aws_relationship":                     DomainFamilyCloudInfra,
	"aws_resource":                         DomainFamilyCloudInfra,
	"aws_resource_policy_permission":       DomainFamilyCloudInfra,
	"aws_security_group_rule":              DomainFamilyCloudInfra,
	"aws_service_attempt":                  DomainFamilyCloudInfra,
	"aws_ssm_host_application":             DomainFamilyCloudInfra,
	"aws_ssm_host_platform":                DomainFamilyCloudInfra,
	"aws_tag_observation":                  DomainFamilyCloudInfra,
	"aws_warning":                          DomainFamilyCloudInfra,
	"azure_cloud_relationship":             DomainFamilyCloudInfra,
	"azure_cloud_resource":                 DomainFamilyCloudInfra,
	"azure_collection_warning":             DomainFamilyCloudInfra,
	"azure_dns_record":                     DomainFamilyCloudInfra,
	"azure_identity_observation":           DomainFamilyCloudInfra,
	"azure_image_reference":                DomainFamilyCloudInfra,
	"azure_resource_change":                DomainFamilyCloudInfra,
	"azure_tag_observation":                DomainFamilyCloudInfra,
	"cloud_resource_vulnerability_posture": DomainFamilyCloudInfra,
	"cloud_security_finding":               DomainFamilyCloudInfra,
	"cloud_trusted_advisor_check":          DomainFamilyCloudInfra,
	"cloud_trusted_advisor_resource":       DomainFamilyCloudInfra,
	"cloudflare_access_app":                DomainFamilyCloudInfra,
	"cloudflare_collection_warning":        DomainFamilyCloudInfra,
	"cloudflare_dns_record":                DomainFamilyCloudInfra,
	"cloudflare_edge_rule":                 DomainFamilyCloudInfra,
	"cloudflare_logpush_job":               DomainFamilyCloudInfra,
	"cloudflare_waf_ruleset":               DomainFamilyCloudInfra,
	"cloudflare_zero_trust_tunnel":         DomainFamilyCloudInfra,
	"cloudflare_zone":                      DomainFamilyCloudInfra,
	"ec2_instance_posture":                 DomainFamilyCloudInfra,
	"gcp_cloud_relationship":               DomainFamilyCloudInfra,
	"gcp_cloud_resource":                   DomainFamilyCloudInfra,
	"gcp_collection_warning":               DomainFamilyCloudInfra,
	"gcp_dns_record":                       DomainFamilyCloudInfra,
	"gcp_image_reference":                  DomainFamilyCloudInfra,
	"gcp_tag_observation":                  DomainFamilyCloudInfra,
	"rds_instance_posture":                 DomainFamilyCloudInfra,
	"s3_bucket_posture":                    DomainFamilyCloudInfra,
	"terraform_state_candidate":            DomainFamilyCloudInfra,
	"terraform_state_module":               DomainFamilyCloudInfra,
	"terraform_state_output":               DomainFamilyCloudInfra,
	"terraform_state_provider_binding":     DomainFamilyCloudInfra,
	"terraform_state_resource":             DomainFamilyCloudInfra,
	"terraform_state_snapshot":             DomainFamilyCloudInfra,
	"terraform_state_tag_observation":      DomainFamilyCloudInfra,
	"terraform_state_warning":              DomainFamilyCloudInfra,

	// cloud_infra (legacy crossplane_* documented in ADR #11944)
	"crossplane_claim":        DomainFamilyCloudInfra,
	"crossplane_claims":       DomainFamilyCloudInfra,
	"crossplane_composition":  DomainFamilyCloudInfra,
	"crossplane_compositions": DomainFamilyCloudInfra,
	"crossplane_resource":     DomainFamilyCloudInfra,
	"crossplane_xrd":          DomainFamilyCloudInfra,
	"crossplane_xrds":         DomainFamilyCloudInfra,

	// cloud_infra (extracted eshu-collector-aws-cloud satellite kinds)
	"collector-aws-cloud.record":   DomainFamilyCloudInfra,
	"collector-aws-cloud.snapshot": DomainFamilyCloudInfra,
	"collector-aws-cloud.warning":  DomainFamilyCloudInfra,

	// identity_secrets (registered: aws_iam_*, gcp_iam_*, eks_*, k8s_*, s3_external_principal_grant, secrets_iam_*, vault_*)
	"aws_iam_access_analyzer_finding":   DomainFamilyIdentitySecrets,
	"aws_iam_instance_profile":          DomainFamilyIdentitySecrets,
	"aws_iam_permission":                DomainFamilyIdentitySecrets,
	"aws_iam_permission_boundary":       DomainFamilyIdentitySecrets,
	"aws_iam_permission_policy":         DomainFamilyIdentitySecrets,
	"aws_iam_policy_attachment":         DomainFamilyIdentitySecrets,
	"aws_iam_principal":                 DomainFamilyIdentitySecrets,
	"aws_iam_trust_policy":              DomainFamilyIdentitySecrets,
	"eks_irsa_annotation":               DomainFamilyIdentitySecrets,
	"eks_pod_identity_association":      DomainFamilyIdentitySecrets,
	"gcp_iam_permission_policy":         DomainFamilyIdentitySecrets,
	"gcp_iam_policy_observation":        DomainFamilyIdentitySecrets,
	"gcp_iam_principal":                 DomainFamilyIdentitySecrets,
	"gcp_iam_trust_policy":              DomainFamilyIdentitySecrets,
	"k8s_gcp_workload_identity_binding": DomainFamilyIdentitySecrets,
	"k8s_rbac_binding":                  DomainFamilyIdentitySecrets,
	"k8s_rbac_role":                     DomainFamilyIdentitySecrets,
	"k8s_service_account":               DomainFamilyIdentitySecrets,
	"k8s_service_account_token_posture": DomainFamilyIdentitySecrets,
	"k8s_workload_identity_use":         DomainFamilyIdentitySecrets,
	"s3_external_principal_grant":       DomainFamilyIdentitySecrets,
	"secrets_iam_coverage_warning":      DomainFamilyIdentitySecrets,
	"vault_acl_policy":                  DomainFamilyIdentitySecrets,
	"vault_auth_mount":                  DomainFamilyIdentitySecrets,
	"vault_auth_role":                   DomainFamilyIdentitySecrets,
	"vault_identity_alias":              DomainFamilyIdentitySecrets,
	"vault_identity_entity":             DomainFamilyIdentitySecrets,
	"vault_identity_group":              DomainFamilyIdentitySecrets,
	"vault_kv_metadata":                 DomainFamilyIdentitySecrets,
	"vault_secret_engine_mount":         DomainFamilyIdentitySecrets,

	// kubernetes_runtime (registered: kubernetes_live.*, oci_registry.*, ci.*)
	"ci.artifact":                             DomainFamilyKubernetesRuntime,
	"ci.deployment_event":                     DomainFamilyKubernetesRuntime,
	"ci.environment_observation":              DomainFamilyKubernetesRuntime,
	"ci.job":                                  DomainFamilyKubernetesRuntime,
	"ci.pipeline_definition":                  DomainFamilyKubernetesRuntime,
	"ci.run":                                  DomainFamilyKubernetesRuntime,
	"ci.step":                                 DomainFamilyKubernetesRuntime,
	"ci.trigger_edge":                         DomainFamilyKubernetesRuntime,
	"ci.warning":                              DomainFamilyKubernetesRuntime,
	"ci.workflow_image_evidence":              DomainFamilyKubernetesRuntime,
	"kubernetes_live.config_map_metadata":     DomainFamilyKubernetesRuntime,
	"kubernetes_live.external_secret":         DomainFamilyKubernetesRuntime,
	"kubernetes_live.gateway_route":           DomainFamilyKubernetesRuntime,
	"kubernetes_live.gitops_application":      DomainFamilyKubernetesRuntime,
	"kubernetes_live.hpa":                     DomainFamilyKubernetesRuntime,
	"kubernetes_live.ingress":                 DomainFamilyKubernetesRuntime,
	"kubernetes_live.namespace":               DomainFamilyKubernetesRuntime,
	"kubernetes_live.network_policy":          DomainFamilyKubernetesRuntime,
	"kubernetes_live.node":                    DomainFamilyKubernetesRuntime,
	"kubernetes_live.pdb":                     DomainFamilyKubernetesRuntime,
	"kubernetes_live.persistent_volume":       DomainFamilyKubernetesRuntime,
	"kubernetes_live.persistent_volume_claim": DomainFamilyKubernetesRuntime,
	"kubernetes_live.platform_resource":       DomainFamilyKubernetesRuntime,
	"kubernetes_live.pod_template":            DomainFamilyKubernetesRuntime,
	"kubernetes_live.relationship":            DomainFamilyKubernetesRuntime,
	"kubernetes_live.secret_metadata":         DomainFamilyKubernetesRuntime,
	"kubernetes_live.service":                 DomainFamilyKubernetesRuntime,
	"kubernetes_live.warning":                 DomainFamilyKubernetesRuntime,
	"oci_registry.image_descriptor":           DomainFamilyKubernetesRuntime,
	"oci_registry.image_index":                DomainFamilyKubernetesRuntime,
	"oci_registry.image_manifest":             DomainFamilyKubernetesRuntime,
	"oci_registry.image_referrer":             DomainFamilyKubernetesRuntime,
	"oci_registry.image_tag_observation":      DomainFamilyKubernetesRuntime,
	"oci_registry.repository":                 DomainFamilyKubernetesRuntime,
	"oci_registry.warning":                    DomainFamilyKubernetesRuntime,

	// supply_chain (registered: attestation.*, package_registry.*, sbom.*, scanner_worker.*, security_alert.*, vulnerability.*)
	"attestation.signature_verification":   DomainFamilySupplyChain,
	"attestation.slsa_provenance":          DomainFamilySupplyChain,
	"attestation.statement":                DomainFamilySupplyChain,
	"package_registry.package":             DomainFamilySupplyChain,
	"package_registry.package_artifact":    DomainFamilySupplyChain,
	"package_registry.package_dependency":  DomainFamilySupplyChain,
	"package_registry.package_version":     DomainFamilySupplyChain,
	"package_registry.registry_event":      DomainFamilySupplyChain,
	"package_registry.repository_hosting":  DomainFamilySupplyChain,
	"package_registry.source_hint":         DomainFamilySupplyChain,
	"package_registry.vulnerability_hint":  DomainFamilySupplyChain,
	"package_registry.warning":             DomainFamilySupplyChain,
	"sbom.component":                       DomainFamilySupplyChain,
	"sbom.dependency_relationship":         DomainFamilySupplyChain,
	"sbom.document":                        DomainFamilySupplyChain,
	"sbom.external_reference":              DomainFamilySupplyChain,
	"sbom.warning":                         DomainFamilySupplyChain,
	"scanner_worker.analysis":              DomainFamilySupplyChain,
	"scanner_worker.warning":               DomainFamilySupplyChain,
	"security_alert.code_scanning_alert":   DomainFamilySupplyChain,
	"security_alert.repository_alert":      DomainFamilySupplyChain,
	"security_alert.scanning_coverage":     DomainFamilySupplyChain,
	"security_alert.secret_scanning_alert": DomainFamilySupplyChain,
	"vulnerability.affected_package":       DomainFamilySupplyChain,
	"vulnerability.affected_product":       DomainFamilySupplyChain,
	"vulnerability.changed_name":           DomainFamilySupplyChain,
	"vulnerability.cve":                    DomainFamilySupplyChain,
	"vulnerability.epss_score":             DomainFamilySupplyChain,
	"vulnerability.go_call_reachability":   DomainFamilySupplyChain,
	"vulnerability.go_module_evidence":     DomainFamilySupplyChain,
	"vulnerability.known_exploited":        DomainFamilySupplyChain,
	"vulnerability.os_package":             DomainFamilySupplyChain,
	"vulnerability.reference":              DomainFamilySupplyChain,
	"vulnerability.source_snapshot":        DomainFamilySupplyChain,
	"vulnerability.suppression":            DomainFamilySupplyChain,
	"vulnerability.warning":                DomainFamilySupplyChain,

	// operations (registered: change.*, incident.*, incident_routing.*, observability.*, service_catalog.*, work_item.*)
	"change.record":                                          DomainFamilyOperations,
	"incident.alert":                                         DomainFamilyOperations,
	"incident.lifecycle_event":                               DomainFamilyOperations,
	"incident.record":                                        DomainFamilyOperations,
	"incident_routing.applied_alert_route":                   DomainFamilyOperations,
	"incident_routing.applied_pagerduty_resource":            DomainFamilyOperations,
	"incident_routing.coverage_warning":                      DomainFamilyOperations,
	"incident_routing.observed_escalation_policy":            DomainFamilyOperations,
	"incident_routing.observed_integration":                  DomainFamilyOperations,
	"incident_routing.observed_pagerduty_escalation_policy":  DomainFamilyOperations,
	"incident_routing.observed_pagerduty_integration":        DomainFamilyOperations,
	"incident_routing.observed_pagerduty_schedule":           DomainFamilyOperations,
	"incident_routing.observed_pagerduty_service":            DomainFamilyOperations,
	"incident_routing.observed_pagerduty_service_dependency": DomainFamilyOperations,
	"incident_routing.observed_schedule":                     DomainFamilyOperations,
	"incident_routing.observed_service":                      DomainFamilyOperations,
	"incident_routing.observed_service_dependency":           DomainFamilyOperations,
	"observability.active_alert":                             DomainFamilyOperations,
	"observability.applied_resource":                         DomainFamilyOperations,
	"observability.applied_sync_state":                       DomainFamilyOperations,
	"observability.contact_point":                            DomainFamilyOperations,
	"observability.coverage_warning":                         DomainFamilyOperations,
	"observability.declared_alert_rule":                      DomainFamilyOperations,
	"observability.declared_dashboard":                       DomainFamilyOperations,
	"observability.declared_datasource":                      DomainFamilyOperations,
	"observability.declared_folder":                          DomainFamilyOperations,
	"observability.declared_log_route":                       DomainFamilyOperations,
	"observability.declared_metric_route":                    DomainFamilyOperations,
	"observability.declared_metric_rule":                     DomainFamilyOperations,
	"observability.declared_scrape_config":                   DomainFamilyOperations,
	"observability.declared_trace_route":                     DomainFamilyOperations,
	"observability.observed_dashboard":                       DomainFamilyOperations,
	"observability.observed_log_signal":                      DomainFamilyOperations,
	"observability.observed_rule":                            DomainFamilyOperations,
	"observability.observed_target":                          DomainFamilyOperations,
	"observability.observed_trace_signal":                    DomainFamilyOperations,
	"observability.service_graph_edge":                       DomainFamilyOperations,
	"observability.source_instance":                          DomainFamilyOperations,
	"service_catalog.api_link":                               DomainFamilyOperations,
	"service_catalog.dependency":                             DomainFamilyOperations,
	"service_catalog.entity":                                 DomainFamilyOperations,
	"service_catalog.operational_link":                       DomainFamilyOperations,
	"service_catalog.ownership":                              DomainFamilyOperations,
	"service_catalog.repository_link":                        DomainFamilyOperations,
	"service_catalog.scorecard_definition":                   DomainFamilyOperations,
	"service_catalog.scorecard_result":                       DomainFamilyOperations,
	"service_catalog.warning":                                DomainFamilyOperations,
	"work_item.external_link":                                DomainFamilyOperations,
	"work_item.field_metadata":                               DomainFamilyOperations,
	"work_item.issue_type_metadata":                          DomainFamilyOperations,
	"work_item.metadata_warning":                             DomainFamilyOperations,
	"work_item.project_metadata":                             DomainFamilyOperations,
	"work_item.record":                                       DomainFamilyOperations,
	"work_item.status_metadata":                              DomainFamilyOperations,
	"work_item.transition":                                   DomainFamilyOperations,
	"work_item.workflow_metadata":                            DomainFamilyOperations,

	// reducer_derived (registered)
	"reducer_aws_cloud_runtime_drift_finding":      DomainFamilyReducerDerived,
	"reducer_cloud_asset_resolution":               DomainFamilyReducerDerived,
	"reducer_code_drifted_finding":                 DomainFamilyReducerDerived,
	"reducer_multi_cloud_runtime_drift_finding":    DomainFamilyReducerDerived,
	"reducer_package_consumption_correlation":      DomainFamilyReducerDerived,
	"reducer_package_ownership_correlation":        DomainFamilyReducerDerived,
	"reducer_package_publication_correlation":      DomainFamilyReducerDerived,
	"reducer_supply_chain_impact_finding":          DomainFamilyReducerDerived,
	"reducer_terraform_config_state_drift_finding": DomainFamilyReducerDerived,

	// reducer_derived (unregistered reducer-emitted kinds)
	"reducer_ci_cd_run_correlation":                     DomainFamilyReducerDerived,
	"reducer_cloud_resource_identity":                   DomainFamilyReducerDerived,
	"reducer_container_image_identity":                  DomainFamilyReducerDerived,
	"reducer_eshu_search_document":                      DomainFamilyReducerDerived,
	"reducer_file_reachability_digest":                  DomainFamilyReducerDerived,
	"reducer_incident_repository_correlation":           DomainFamilyReducerDerived,
	"reducer_kubernetes_correlation":                    DomainFamilyReducerDerived,
	"reducer_observability_coverage_correlation":        DomainFamilyReducerDerived,
	"reducer_platform_materialization":                  DomainFamilyReducerDerived,
	"reducer_sbom_attestation_attachment":               DomainFamilyReducerDerived,
	"reducer_secrets_iam_identity_trust_chain":          DomainFamilyReducerDerived,
	"reducer_secrets_iam_posture_gap":                   DomainFamilyReducerDerived,
	"reducer_secrets_iam_privilege_posture_observation": DomainFamilyReducerDerived,
	"reducer_secrets_iam_secret_access_path":            DomainFamilyReducerDerived,
	"reducer_secrets_iam_vault_cloud_bridge":            DomainFamilyReducerDerived,
	"reducer_security_alert_reconciliation":             DomainFamilyReducerDerived,
	"reducer_service_catalog_correlation":               DomainFamilyReducerDerived,
	"reducer_workload_identity":                         DomainFamilyReducerDerived,
}
