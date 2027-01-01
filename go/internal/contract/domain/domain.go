// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Domain identifies a reducer-owned truth or projection domain.
type Domain string

const (
	// DomainAdvisoryGroupProjection projects qualifying supply-chain impact
	// canonical winners into AdvisoryGroup anchor nodes linked from their
	// Repository by AFFECTED_BY, one intent per advisory group (#10411).
	DomainAdvisoryGroupProjection Domain = "advisory_group_projection"
	// DomainAWSCloudImageMaterialization owns AWS image relationship materialization.
	DomainAWSCloudImageMaterialization Domain = "aws_cloud_image_materialization"
	// DomainAWSCloudRuntimeDrift owns AWS runtime drift correlation.
	DomainAWSCloudRuntimeDrift Domain = "aws_cloud_runtime_drift"
	// DomainAWSRelationshipMaterialization owns AWS relationship materialization.
	DomainAWSRelationshipMaterialization Domain = "aws_relationship_materialization"
	// DomainAWSResourceMaterialization owns AWS resource materialization.
	DomainAWSResourceMaterialization Domain = "aws_resource_materialization"
	// DomainAzureRelationshipMaterialization owns Azure relationship materialization.
	DomainAzureRelationshipMaterialization Domain = "azure_relationship_materialization"
	// DomainAzureResourceMaterialization owns Azure resource materialization.
	DomainAzureResourceMaterialization Domain = "azure_resource_materialization"
	// DomainCICDRunCorrelation owns CI/CD run correlation.
	DomainCICDRunCorrelation Domain = "ci_cd_run_correlation"
	// DomainCloudAssetResolution owns cloud asset resolution.
	DomainCloudAssetResolution Domain = "cloud_asset_resolution"
	// DomainCloudInventoryAdmission owns cloud inventory admission.
	DomainCloudInventoryAdmission Domain = "cloud_inventory_admission"
	// DomainCloudResourceOwnershipCorrelation correlates ECR repositories and
	// Lambda functions to owning repositories with derived DERIVED_OWNED_BY
	// provenance edges (#12462).
	DomainCloudResourceOwnershipCorrelation Domain = "cloud_resource_ownership_correlation"
	// DomainCloudSecurityFindingMaterialization owns normalized cloud security
	// finding node materialization, cross-source deduplication, resource AFFECTS
	// correlation, and per-source-service lifecycle retraction (#12405).
	DomainCloudSecurityFindingMaterialization Domain = "cloud_security_finding_materialization"
	// DomainCloudflareResourceMaterialization owns Cloudflare resource node
	// materialization, cross-cloud origin correlation, and origin-bypass detection.
	DomainCloudflareResourceMaterialization Domain = "cloudflare_resource_materialization"
	// DomainCodeCallMaterialization owns code-call materialization.
	DomainCodeCallMaterialization Domain = "code_call_materialization"
	// DomainCodeDrifted owns drifted parallel-implementation materialization
	// (epic #6833, child #6837).
	DomainCodeDrifted Domain = "code_drifted"
	// DomainCodeFunctionSummary owns code function summaries.
	DomainCodeFunctionSummary Domain = "code_function_summary"
	// DomainCodeImportRepoEdge owns code-import repository edges.
	DomainCodeImportRepoEdge Domain = "code_import_repo_edge"
	// DomainCodeInterprocEvidence owns interprocedural evidence.
	DomainCodeInterprocEvidence Domain = "code_interproc_evidence"
	// DomainCodeTaintEvidence owns code taint evidence.
	DomainCodeTaintEvidence Domain = "code_taint_evidence"
	// DomainCodeValueFlowRefresh re-runs the global value-flow fixpoint after
	// late producers land (issue #6785).
	DomainCodeValueFlowRefresh Domain = "code_value_flow_refresh"
	// DomainCodeownersOwnership owns CODEOWNERS materialization.
	DomainCodeownersOwnership Domain = "codeowners_ownership"
	// DomainRuntimeDeclarationProjection projects runtime_declaration.version
	// facts into Repository-[:DECLARES_RUNTIME]->RuntimeDeclaration (#8816).
	DomainRuntimeDeclarationProjection Domain = "runtime_declaration_projection"
	// DomainConfigStateDrift owns configuration-state drift correlation.
	DomainConfigStateDrift Domain = "config_state_drift"
	// DomainContainerImageIdentity owns container image identity.
	DomainContainerImageIdentity Domain = "container_image_identity"
	// DomainCrossplaneSatisfiedByMaterialization owns Crossplane claim edges.
	DomainCrossplaneSatisfiedByMaterialization Domain = "crossplane_satisfied_by_materialization"
	// DomainDataLineage reserves the data-lineage domain identifier.
	DomainDataLineage Domain = "data_lineage"
	// DomainDeployableUnitCorrelation owns deployable-unit correlation.
	DomainDeployableUnitCorrelation Domain = "deployable_unit_correlation"
	// DomainDeploymentMapping owns deployment mapping.
	DomainDeploymentMapping Domain = "deployment_mapping"
	// DomainDNSRecordMaterialization owns multi-cloud DNS record Postgres + graph materialization (#12224).
	DomainDNSRecordMaterialization Domain = "dns_record_materialization"
	// DomainDocumentationMaterialization owns documentation edge materialization.
	DomainDocumentationMaterialization Domain = "documentation_materialization"
	// DomainEC2BlockDeviceKMSPostureMaterialization owns EC2 block-device posture.
	DomainEC2BlockDeviceKMSPostureMaterialization Domain = "ec2_block_device_kms_posture_materialization"
	// DomainEC2InstanceIdentityMaterialization owns EC2 instance identity augmentation.
	DomainEC2InstanceIdentityMaterialization Domain = "ec2_instance_identity_materialization"
	// DomainEC2InstanceNodeMaterialization owns EC2 instance node materialization.
	DomainEC2InstanceNodeMaterialization Domain = "ec2_instance_node_materialization"
	// DomainEC2InternetExposureMaterialization owns EC2 exposure posture.
	DomainEC2InternetExposureMaterialization Domain = "ec2_internet_exposure_materialization"
	// DomainEC2UsesProfileMaterialization owns EC2 instance-profile edges.
	DomainEC2UsesProfileMaterialization Domain = "ec2_uses_profile_materialization"
	// DomainEshuSearchDocument owns curated search-document projection.
	DomainEshuSearchDocument Domain = "eshu_search_document"
	// DomainGCPRelationshipMaterialization owns GCP relationship materialization.
	DomainGCPRelationshipMaterialization Domain = "gcp_relationship_materialization"
	// DomainGCPResourceMaterialization owns GCP resource materialization.
	DomainGCPResourceMaterialization Domain = "gcp_resource_materialization"
	// DomainGovernance reserves the governance domain identifier.
	DomainGovernance Domain = "governance"
	// DomainIAMCanAssumeMaterialization owns IAM CAN_ASSUME edges.
	DomainIAMCanAssumeMaterialization Domain = "iam_can_assume_materialization"
	// DomainIAMCanPerformMaterialization owns IAM CAN_PERFORM edges.
	DomainIAMCanPerformMaterialization Domain = "iam_can_perform_materialization"
	// DomainIAMEscalationMaterialization owns IAM escalation edges.
	DomainIAMEscalationMaterialization Domain = "iam_escalation_materialization"
	// DomainIAMInstanceProfileRoleMaterialization owns instance-profile role edges.
	DomainIAMInstanceProfileRoleMaterialization Domain = "iam_instance_profile_role_materialization"
	// DomainIncidentRepositoryCorrelation owns incident-to-repository correlation.
	DomainIncidentRepositoryCorrelation Domain = "incident_repository_correlation"
	// DomainIncidentRoutingMaterialization owns incident-routing materialization.
	DomainIncidentRoutingMaterialization Domain = "incident_routing_materialization"
	// DomainInheritanceMaterialization owns inheritance edge materialization.
	DomainInheritanceMaterialization Domain = "inheritance_materialization"
	// DomainKubernetesCorrelation owns Kubernetes correlation.
	DomainKubernetesCorrelation Domain = "kubernetes_correlation"
	// DomainKubernetesCorrelationMaterialization owns Kubernetes correlation edges.
	DomainKubernetesCorrelationMaterialization Domain = "kubernetes_correlation_materialization"
	// DomainKubernetesNamespaceMaterialization owns Kubernetes namespace nodes.
	DomainKubernetesNamespaceMaterialization Domain = "kubernetes_namespace_materialization"
	// DomainKubernetesTopologyMaterialization owns live Kubernetes topology
	// nodes and intra-cluster edges (#12231).
	DomainKubernetesTopologyMaterialization Domain = "kubernetes_topology_materialization"
	// DomainKubernetesWorkloadMaterialization owns Kubernetes workload nodes.
	DomainKubernetesWorkloadMaterialization Domain = "kubernetes_workload_materialization"
	// DomainMultiCloudRuntimeDrift owns provider-neutral runtime drift.
	DomainMultiCloudRuntimeDrift Domain = "multi_cloud_runtime_drift"
	// DomainObservabilityCoverageCorrelation owns observability correlation.
	DomainObservabilityCoverageCorrelation Domain = "observability_coverage_correlation"
	// DomainObservabilityCoverageMaterialization owns observability coverage edges.
	DomainObservabilityCoverageMaterialization Domain = "observability_coverage_materialization"
	// DomainOwnership reserves the ownership domain identifier.
	DomainOwnership Domain = "ownership"
	// DomainPackageSourceCorrelation owns package-source correlation.
	DomainPackageSourceCorrelation Domain = "package_source_correlation"
	// DomainPlatformInfraMaterialization owns platform-infrastructure materialization.
	DomainPlatformInfraMaterialization Domain = "platform_infra_materialization"
	// DomainRDSPostureMaterialization owns RDS posture materialization.
	DomainRDSPostureMaterialization Domain = "rds_posture_materialization"
	// DomainRationaleMaterialization owns rationale edge materialization.
	DomainRationaleMaterialization Domain = "rationale_materialization"
	// DomainS3ExternalPrincipalGrantMaterialization owns S3 external-principal grants.
	DomainS3ExternalPrincipalGrantMaterialization Domain = "s3_external_principal_grant_materialization"
	// DomainS3InternetExposureMaterialization owns S3 exposure posture.
	DomainS3InternetExposureMaterialization Domain = "s3_internet_exposure_materialization"
	// DomainS3LogsToMaterialization owns S3 logging edges.
	DomainS3LogsToMaterialization Domain = "s3_logs_to_materialization"
	// DomainSBOMAttestationAttachment owns SBOM attestation attachment.
	DomainSBOMAttestationAttachment Domain = "sbom_attestation_attachment"
	// DomainSSMHostInventoryMaterialization owns SSM host inventory observation
	// nodes and their platform-pairing edges (eshu-hq/eshu#9558).
	DomainSSMHostInventoryMaterialization Domain = "ssm_host_inventory_materialization"
	// DomainSQLRelationshipMaterialization owns SQL relationship materialization.
	DomainSQLRelationshipMaterialization Domain = "sql_relationship_materialization"
	// DomainSecretsIAMGraphProjection owns secrets/IAM graph projection.
	DomainSecretsIAMGraphProjection Domain = "secrets_iam_graph_projection"
	// DomainSecretsIAMTrustChain owns secrets/IAM trust correlation.
	DomainSecretsIAMTrustChain Domain = "secrets_iam_trust_chain" // #nosec G101 -- domain identifier, not a credential
	// DomainSecurityAlertReconciliation owns security-alert reconciliation.
	DomainSecurityAlertReconciliation Domain = "security_alert_reconciliation"
	// DomainSecurityGroupCidrMaterialization owns security-group endpoint nodes.
	DomainSecurityGroupCidrMaterialization Domain = "security_group_cidr_materialization"
	// DomainSecurityGroupReachabilityMaterialization owns security-group reachability edges.
	DomainSecurityGroupReachabilityMaterialization Domain = "security_group_reachability_materialization"
	// DomainSecurityGroupRuleMaterialization owns security-group rule nodes.
	DomainSecurityGroupRuleMaterialization Domain = "security_group_rule_materialization"
	// DomainSemanticEntityMaterialization owns semantic entity materialization.
	DomainSemanticEntityMaterialization Domain = "semantic_entity_materialization"
	// DomainServiceCatalogCorrelation owns service-catalog correlation.
	DomainServiceCatalogCorrelation Domain = "service_catalog_correlation"
	// DomainShellExecMaterialization owns shell-exec materialization.
	DomainShellExecMaterialization Domain = "shell_exec_materialization"
	// DomainSubmodulePin owns submodule pin materialization.
	DomainSubmodulePin Domain = "submodule_pin"
	// DomainSupplyChainImpact owns supply-chain impact correlation.
	DomainSupplyChainImpact Domain = "supply_chain_impact"
	// DomainTerraformCatalogProjection projects Terraform provider and module
	// declarations from active file facts and terraform_state_provider_binding
	// facts into PostgreSQL catalog tables (#12225).
	DomainTerraformCatalogProjection Domain = "terraform_catalog_projection"
	// DomainTerraformStateCloudMaterialization owns exact ARN graph
	// materialization of (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
	// edges (#12219).
	DomainTerraformStateCloudMaterialization Domain = "terraform_state_cloud_materialization"
	// DomainGCPIAMBindingReadModel owns the gcp_iam_bindings_current read
	// model of GCP IAM policy bindings (eshu-hq/eshu#12262).
	DomainGCPIAMBindingReadModel Domain = "gcp_iam_binding_read_model"
	// DomainWorkItemReadModel owns the work_items_current read model
	// (eshu-hq/eshu#12262).
	DomainWorkItemReadModel Domain = "work_item_read_model"
	// DomainWorkloadCloudRelationshipMaterialization owns workload-cloud edges.
	DomainWorkloadCloudRelationshipMaterialization Domain = "workload_cloud_relationship_materialization"
	// DomainWorkloadIdentity owns workload identity resolution.
	DomainWorkloadIdentity Domain = "workload_identity"
	// DomainWorkloadMaterialization owns workload materialization.
	DomainWorkloadMaterialization Domain = "workload_materialization"
)

const (
	// DomainRepoDependency identifies repository dependency projection work.
	DomainRepoDependency = "repo_dependency"
	// DomainWorkloadDependency identifies workload dependency projection work.
	DomainWorkloadDependency = "workload_dependency"
	// DomainCodeCalls identifies code-call projection work.
	DomainCodeCalls = "code_calls"
	// DomainSQLRelationships identifies SQL relationship projection work.
	DomainSQLRelationships = "sql_relationships"
	// DomainShellExec identifies shell-exec projection work.
	DomainShellExec = "shell_exec"
	// DomainInheritanceEdges identifies inheritance projection work.
	DomainInheritanceEdges = "inheritance_edges"
	// DomainDocumentationEdges identifies documentation projection work.
	DomainDocumentationEdges = "documentation_edges"
	// DomainRationaleEdges identifies rationale projection work.
	DomainRationaleEdges = "rationale_edges"
	// DomainDeployableUnitEdges identifies deployable-unit projection work.
	DomainDeployableUnitEdges = "deployable_unit_edges"
	// DomainHandlesRoute identifies route-handler projection work.
	DomainHandlesRoute = "handles_route"
	// DomainRunsIn identifies runtime-placement projection work.
	DomainRunsIn = "runs_in"
	// DomainInvokesCloudAction identifies cloud-action projection work.
	DomainInvokesCloudAction = "invokes_cloud_action"
	// DomainCodeownersOwnershipEdges identifies CODEOWNERS projection work.
	DomainCodeownersOwnershipEdges = "codeowners_ownership_edges"
	// DomainSubmodulePinEdges identifies submodule-pin projection work.
	DomainSubmodulePinEdges = "submodule_pin_edges"
	// DomainSearchVectorBuild identifies search-vector build work.
	DomainSearchVectorBuild Domain = "search_vector_build"
)

// ProjectionDomains returns the complete set of reducer-owned shared/edge
// projection domains, in the same order the reducer root's
// allProjectionDomains var used to declare them (moved here from
// shared_projection.go, issue #6061). It is the authoritative registry the
// reducer root's AllDomains uses for the capability surface inventory (that
// function and the var it reads live in the root, not here, since this leaf
// must not import the root back). It is a superset of the domains the shared
// partition worker itself drains: code_calls, repo_dependency, and
// deployable_unit_edges are driven by dedicated projection runners but are
// still reducer-owned domains that must appear in the inventory.
func ProjectionDomains() []Domain {
	return []Domain{
		DomainRepoDependency,
		DomainWorkloadDependency,
		DomainCodeCalls,
		DomainSQLRelationships,
		DomainShellExec,
		DomainInheritanceEdges,
		DomainDocumentationEdges,
		DomainRationaleEdges,
		DomainDeployableUnitEdges,
		DomainHandlesRoute,
		DomainRunsIn,
		DomainInvokesCloudAction,
		DomainCodeownersOwnershipEdges,
		DomainSubmodulePinEdges,
	}
}

// RationaleEvidenceSource is the evidence_source the rationale EXPLAINS edge
// family writes under, kept as its own constant (rather than the shared
// projection runner's global evidence source) because a promoted edge domain
// keeps its handler's original evidence_source (moved here from the reducer
// root's rationale_edge_materialization.go, issue #6061).
const RationaleEvidenceSource = "reducer/rationale"

var knownDomains = map[Domain]struct{}{
	DomainAdvisoryGroupProjection:                  {},
	DomainWorkloadIdentity:                         {},
	DomainDeployableUnitCorrelation:                {},
	DomainCloudAssetResolution:                     {},
	DomainDeploymentMapping:                        {},
	DomainDNSRecordMaterialization:                 {},
	DomainDataLineage:                              {},
	DomainCodeInterprocEvidence:                    {},
	DomainCodeTaintEvidence:                        {},
	DomainCodeFunctionSummary:                      {},
	DomainCodeValueFlowRefresh:                     {},
	DomainOwnership:                                {},
	DomainGovernance:                               {},
	DomainWorkloadMaterialization:                  {},
	DomainCodeCallMaterialization:                  {},
	DomainCodeDrifted:                              {},
	DomainPlatformInfraMaterialization:             {},
	DomainSemanticEntityMaterialization:            {},
	DomainSQLRelationshipMaterialization:           {},
	DomainShellExecMaterialization:                 {},
	DomainInheritanceMaterialization:               {},
	DomainDocumentationMaterialization:             {},
	DomainRationaleMaterialization:                 {},
	DomainCodeownersOwnership:                      {},
	DomainSubmodulePin:                             {},
	DomainRuntimeDeclarationProjection:             {},
	DomainConfigStateDrift:                         {},
	DomainPackageSourceCorrelation:                 {},
	DomainCodeImportRepoEdge:                       {},
	DomainContainerImageIdentity:                   {},
	DomainCICDRunCorrelation:                       {},
	DomainServiceCatalogCorrelation:                {},
	DomainSBOMAttestationAttachment:                {},
	DomainSSMHostInventoryMaterialization:          {},
	DomainTerraformCatalogProjection:               {},
	DomainTerraformStateCloudMaterialization:       {},
	DomainSupplyChainImpact:                        {},
	DomainSecurityAlertReconciliation:              {},
	DomainSecretsIAMTrustChain:                     {},
	DomainAWSCloudRuntimeDrift:                     {},
	DomainMultiCloudRuntimeDrift:                   {},
	DomainAWSResourceMaterialization:               {},
	DomainGCPResourceMaterialization:               {},
	DomainAzureResourceMaterialization:             {},
	DomainGCPRelationshipMaterialization:           {},
	DomainAzureRelationshipMaterialization:         {},
	DomainWorkloadCloudRelationshipMaterialization: {},
	DomainEC2InstanceNodeMaterialization:           {},
	DomainEC2InstanceIdentityMaterialization:       {},
	DomainAWSRelationshipMaterialization:           {},
	DomainAWSCloudImageMaterialization:             {},
	DomainObservabilityCoverageCorrelation:         {},
	DomainObservabilityCoverageMaterialization:     {},
	DomainKubernetesCorrelation:                    {},
	DomainKubernetesWorkloadMaterialization:        {},
	DomainKubernetesCorrelationMaterialization:     {},
	DomainKubernetesNamespaceMaterialization:       {},
	DomainKubernetesTopologyMaterialization:        {},
	DomainCrossplaneSatisfiedByMaterialization:     {},
	DomainSecurityGroupCidrMaterialization:         {},
	DomainSecurityGroupRuleMaterialization:         {},
	DomainSecurityGroupReachabilityMaterialization: {},
	DomainIAMCanAssumeMaterialization:              {},
	DomainS3LogsToMaterialization:                  {},
	DomainS3ExternalPrincipalGrantMaterialization:  {},
	DomainRDSPostureMaterialization:                {},
	DomainEC2UsesProfileMaterialization:            {},
	DomainIAMInstanceProfileRoleMaterialization:    {},
	DomainEC2InternetExposureMaterialization:       {},
	DomainEC2BlockDeviceKMSPostureMaterialization:  {},
	DomainS3InternetExposureMaterialization:        {},
	DomainIAMEscalationMaterialization:             {},
	DomainIAMCanPerformMaterialization:             {},
	DomainIncidentRoutingMaterialization:           {},
	DomainIncidentRepositoryCorrelation:            {},
	DomainWorkItemReadModel:                        {},
	DomainGCPIAMBindingReadModel:                   {},
	DomainSecretsIAMGraphProjection:                {},
	DomainCloudInventoryAdmission:                  {},
	DomainCloudResourceOwnershipCorrelation:        {},
	DomainCloudSecurityFindingMaterialization:      {},
	DomainCloudflareResourceMaterialization:        {},
	DomainEshuSearchDocument:                       {},
}

// KnownDomains returns the validation set in deterministic order: the static
// catalog plus every domain registered from a validated rule-pack manifest
// (see RegisterRulePackDomain).
func KnownDomains() []Domain {
	rulePackMu.RLock()
	domains := make([]Domain, 0, len(knownDomains)+len(rulePackDomains))
	for domain := range knownDomains {
		domains = append(domains, domain)
	}
	for domain := range rulePackDomains {
		domains = append(domains, domain)
	}
	rulePackMu.RUnlock()
	sort.Slice(domains, func(i, j int) bool { return domains[i] < domains[j] })
	return domains
}

// ParseDomain converts one raw string into a known reducer domain.
func ParseDomain(raw string) (Domain, error) {
	domain := Domain(strings.TrimSpace(raw))
	if err := domain.Validate(); err != nil {
		return "", err
	}
	return domain, nil
}

// Validate checks that the reducer domain is explicit and known.
func (domain Domain) Validate() error {
	if strings.TrimSpace(string(domain)) == "" {
		return fmt.Errorf("domain must not be blank")
	}
	if _, ok := knownDomains[domain]; ok {
		return nil
	}
	if _, ok := RulePackLane(domain); ok {
		return nil
	}
	return fmt.Errorf("unknown reducer domain %q", domain)
}

// GenerationFreshnessCheck reports whether the given generation is still
// the active generation for the scope.
type GenerationFreshnessCheck func(ctx context.Context, scopeID, generationID string) (bool, error)
