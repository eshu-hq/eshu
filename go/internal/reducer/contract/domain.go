// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// Domain identifies a reducer-owned truth or projection domain. It aliases
// the Layer 0 contract domain: this package keeps the constant names its
// callers use, and every behavior delegates to contract/domain, the single
// implementation.
type Domain = contractdomain.Domain

const (
	// DomainAdvisoryGroupProjection projects qualifying supply-chain impact
	// canonical winners into AdvisoryGroup anchor nodes linked from their
	// Repository by AFFECTED_BY, one intent per advisory group (#10411).
	DomainAdvisoryGroupProjection = contractdomain.DomainAdvisoryGroupProjection
	// DomainAWSCloudImageMaterialization owns AWS image relationship materialization.
	DomainAWSCloudImageMaterialization = contractdomain.DomainAWSCloudImageMaterialization
	// DomainAWSCloudRuntimeDrift owns AWS runtime drift correlation.
	DomainAWSCloudRuntimeDrift = contractdomain.DomainAWSCloudRuntimeDrift
	// DomainAWSRelationshipMaterialization owns AWS relationship materialization.
	DomainAWSRelationshipMaterialization = contractdomain.DomainAWSRelationshipMaterialization
	// DomainAWSResourceMaterialization owns AWS resource materialization.
	DomainAWSResourceMaterialization = contractdomain.DomainAWSResourceMaterialization
	// DomainAzureRelationshipMaterialization owns Azure relationship materialization.
	DomainAzureRelationshipMaterialization = contractdomain.DomainAzureRelationshipMaterialization
	// DomainAzureResourceMaterialization owns Azure resource materialization.
	DomainAzureResourceMaterialization = contractdomain.DomainAzureResourceMaterialization
	// DomainCICDRunCorrelation owns CI/CD run correlation.
	DomainCICDRunCorrelation = contractdomain.DomainCICDRunCorrelation
	// DomainCloudAssetResolution owns cloud asset resolution.
	DomainCloudAssetResolution = contractdomain.DomainCloudAssetResolution
	// DomainCloudInventoryAdmission owns cloud inventory admission.
	DomainCloudInventoryAdmission = contractdomain.DomainCloudInventoryAdmission
	// DomainCloudResourceOwnershipCorrelation correlates ECR repositories and
	// Lambda functions to owning repositories with derived DERIVED_OWNED_BY
	// provenance edges (#12462).
	DomainCloudResourceOwnershipCorrelation = contractdomain.DomainCloudResourceOwnershipCorrelation
	// DomainCloudSecurityFindingMaterialization owns normalized cloud security
	// finding node materialization, cross-source deduplication, resource AFFECTS
	// correlation, and per-source-service lifecycle retraction (#12405).
	DomainCloudSecurityFindingMaterialization = contractdomain.DomainCloudSecurityFindingMaterialization
	// DomainCloudflareResourceMaterialization owns Cloudflare resource node
	// materialization, cross-cloud origin correlation, and origin-bypass detection.
	DomainCloudflareResourceMaterialization = contractdomain.DomainCloudflareResourceMaterialization
	// DomainCodeCallMaterialization owns code-call materialization.
	DomainCodeCallMaterialization = contractdomain.DomainCodeCallMaterialization
	// DomainCodeDrifted owns drifted parallel-implementation materialization
	// (epic #6833, child #6837).
	DomainCodeDrifted = contractdomain.DomainCodeDrifted
	// DomainCodeFunctionSummary owns code function summaries.
	DomainCodeFunctionSummary = contractdomain.DomainCodeFunctionSummary
	// DomainCodeImportRepoEdge owns code-import repository edges.
	DomainCodeImportRepoEdge = contractdomain.DomainCodeImportRepoEdge
	// DomainCodeInterprocEvidence owns interprocedural evidence.
	DomainCodeInterprocEvidence = contractdomain.DomainCodeInterprocEvidence
	// DomainCodeTaintEvidence owns code taint evidence.
	DomainCodeTaintEvidence = contractdomain.DomainCodeTaintEvidence
	// DomainCodeValueFlowRefresh re-runs the global value-flow fixpoint after
	// late producers land (issue #6785).
	DomainCodeValueFlowRefresh = contractdomain.DomainCodeValueFlowRefresh
	// DomainCodeownersOwnership owns CODEOWNERS materialization.
	DomainCodeownersOwnership = contractdomain.DomainCodeownersOwnership
	// DomainRuntimeDeclarationProjection projects runtime_declaration.version
	// facts into Repository-[:DECLARES_RUNTIME]->RuntimeDeclaration (#8816).
	DomainRuntimeDeclarationProjection = contractdomain.DomainRuntimeDeclarationProjection
	// DomainConfigStateDrift owns configuration-state drift correlation.
	DomainConfigStateDrift = contractdomain.DomainConfigStateDrift
	// DomainContainerImageIdentity owns container image identity.
	DomainContainerImageIdentity = contractdomain.DomainContainerImageIdentity
	// DomainCrossplaneSatisfiedByMaterialization owns Crossplane claim edges.
	DomainCrossplaneSatisfiedByMaterialization = contractdomain.DomainCrossplaneSatisfiedByMaterialization
	// DomainDataLineage reserves the data-lineage domain identifier.
	DomainDataLineage = contractdomain.DomainDataLineage
	// DomainDeployableUnitCorrelation owns deployable-unit correlation.
	DomainDeployableUnitCorrelation = contractdomain.DomainDeployableUnitCorrelation
	// DomainDeploymentMapping owns deployment mapping.
	DomainDeploymentMapping = contractdomain.DomainDeploymentMapping
	// DomainDNSRecordMaterialization owns multi-cloud DNS record Postgres + graph materialization (#12224).
	DomainDNSRecordMaterialization = contractdomain.DomainDNSRecordMaterialization
	// DomainDocumentationMaterialization owns documentation edge materialization.
	DomainDocumentationMaterialization = contractdomain.DomainDocumentationMaterialization
	// DomainEC2BlockDeviceKMSPostureMaterialization owns EC2 block-device posture.
	DomainEC2BlockDeviceKMSPostureMaterialization = contractdomain.DomainEC2BlockDeviceKMSPostureMaterialization
	// DomainEC2InstanceIdentityMaterialization owns EC2 instance identity augmentation.
	DomainEC2InstanceIdentityMaterialization = contractdomain.DomainEC2InstanceIdentityMaterialization
	// DomainEC2InstanceNodeMaterialization owns EC2 instance node materialization.
	DomainEC2InstanceNodeMaterialization = contractdomain.DomainEC2InstanceNodeMaterialization
	// DomainEC2InternetExposureMaterialization owns EC2 exposure posture.
	DomainEC2InternetExposureMaterialization = contractdomain.DomainEC2InternetExposureMaterialization
	// DomainEC2UsesProfileMaterialization owns EC2 instance-profile edges.
	DomainEC2UsesProfileMaterialization = contractdomain.DomainEC2UsesProfileMaterialization
	// DomainEshuSearchDocument owns curated search-document projection.
	DomainEshuSearchDocument = contractdomain.DomainEshuSearchDocument
	// DomainGCPRelationshipMaterialization owns GCP relationship materialization.
	DomainGCPRelationshipMaterialization = contractdomain.DomainGCPRelationshipMaterialization
	// DomainGCPResourceMaterialization owns GCP resource materialization.
	DomainGCPResourceMaterialization = contractdomain.DomainGCPResourceMaterialization
	// DomainGovernance reserves the governance domain identifier.
	DomainGovernance = contractdomain.DomainGovernance
	// DomainIAMCanAssumeMaterialization owns IAM CAN_ASSUME edges.
	DomainIAMCanAssumeMaterialization = contractdomain.DomainIAMCanAssumeMaterialization
	// DomainIAMCanPerformMaterialization owns IAM CAN_PERFORM edges.
	DomainIAMCanPerformMaterialization = contractdomain.DomainIAMCanPerformMaterialization
	// DomainIAMEscalationMaterialization owns IAM escalation edges.
	DomainIAMEscalationMaterialization = contractdomain.DomainIAMEscalationMaterialization
	// DomainIAMInstanceProfileRoleMaterialization owns instance-profile role edges.
	DomainIAMInstanceProfileRoleMaterialization = contractdomain.DomainIAMInstanceProfileRoleMaterialization
	// DomainIncidentRepositoryCorrelation owns incident-to-repository correlation.
	DomainIncidentRepositoryCorrelation = contractdomain.DomainIncidentRepositoryCorrelation
	// DomainIncidentRoutingMaterialization owns incident-routing materialization.
	DomainIncidentRoutingMaterialization = contractdomain.DomainIncidentRoutingMaterialization
	// DomainInheritanceMaterialization owns inheritance edge materialization.
	DomainInheritanceMaterialization = contractdomain.DomainInheritanceMaterialization
	// DomainKubernetesCorrelation owns Kubernetes correlation.
	DomainKubernetesCorrelation = contractdomain.DomainKubernetesCorrelation
	// DomainKubernetesCorrelationMaterialization owns Kubernetes correlation edges.
	DomainKubernetesCorrelationMaterialization = contractdomain.DomainKubernetesCorrelationMaterialization
	// DomainKubernetesNamespaceMaterialization owns Kubernetes namespace nodes.
	DomainKubernetesNamespaceMaterialization = contractdomain.DomainKubernetesNamespaceMaterialization
	// DomainKubernetesTopologyMaterialization owns live Kubernetes topology
	// nodes and intra-cluster edges (#12231).
	DomainKubernetesTopologyMaterialization = contractdomain.DomainKubernetesTopologyMaterialization
	// DomainKubernetesWorkloadMaterialization owns Kubernetes workload nodes.
	DomainKubernetesWorkloadMaterialization = contractdomain.DomainKubernetesWorkloadMaterialization
	// DomainMultiCloudRuntimeDrift owns provider-neutral runtime drift.
	DomainMultiCloudRuntimeDrift = contractdomain.DomainMultiCloudRuntimeDrift
	// DomainObservabilityCoverageCorrelation owns observability correlation.
	DomainObservabilityCoverageCorrelation = contractdomain.DomainObservabilityCoverageCorrelation
	// DomainObservabilityCoverageMaterialization owns observability coverage edges.
	DomainObservabilityCoverageMaterialization = contractdomain.DomainObservabilityCoverageMaterialization
	// DomainOwnership reserves the ownership domain identifier.
	DomainOwnership = contractdomain.DomainOwnership
	// DomainPackageSourceCorrelation owns package-source correlation.
	DomainPackageSourceCorrelation = contractdomain.DomainPackageSourceCorrelation
	// DomainPlatformInfraMaterialization owns platform-infrastructure materialization.
	DomainPlatformInfraMaterialization = contractdomain.DomainPlatformInfraMaterialization
	// DomainRDSPostureMaterialization owns RDS posture materialization.
	DomainRDSPostureMaterialization = contractdomain.DomainRDSPostureMaterialization
	// DomainRationaleMaterialization owns rationale edge materialization.
	DomainRationaleMaterialization = contractdomain.DomainRationaleMaterialization
	// DomainS3ExternalPrincipalGrantMaterialization owns S3 external-principal grants.
	DomainS3ExternalPrincipalGrantMaterialization = contractdomain.DomainS3ExternalPrincipalGrantMaterialization
	// DomainS3InternetExposureMaterialization owns S3 exposure posture.
	DomainS3InternetExposureMaterialization = contractdomain.DomainS3InternetExposureMaterialization
	// DomainS3LogsToMaterialization owns S3 logging edges.
	DomainS3LogsToMaterialization = contractdomain.DomainS3LogsToMaterialization
	// DomainSBOMAttestationAttachment owns SBOM attestation attachment.
	DomainSBOMAttestationAttachment = contractdomain.DomainSBOMAttestationAttachment
	// DomainSSMHostInventoryMaterialization owns SSM host inventory observation
	// nodes and their platform-pairing edges (eshu-hq/eshu#9558).
	DomainSSMHostInventoryMaterialization = contractdomain.DomainSSMHostInventoryMaterialization
	// DomainSQLRelationshipMaterialization owns SQL relationship materialization.
	DomainSQLRelationshipMaterialization = contractdomain.DomainSQLRelationshipMaterialization
	// DomainSecretsIAMGraphProjection owns secrets/IAM graph projection.
	DomainSecretsIAMGraphProjection = contractdomain.DomainSecretsIAMGraphProjection
	// DomainSecretsIAMTrustChain owns secrets/IAM trust correlation.
	DomainSecretsIAMTrustChain Domain = "secrets_iam_trust_chain" // #nosec G101 -- domain identifier, not a credential
	// DomainSecurityAlertReconciliation owns security-alert reconciliation.
	DomainSecurityAlertReconciliation = contractdomain.DomainSecurityAlertReconciliation
	// DomainSecurityGroupCidrMaterialization owns security-group endpoint nodes.
	DomainSecurityGroupCidrMaterialization = contractdomain.DomainSecurityGroupCidrMaterialization
	// DomainSecurityGroupReachabilityMaterialization owns security-group reachability edges.
	DomainSecurityGroupReachabilityMaterialization = contractdomain.DomainSecurityGroupReachabilityMaterialization
	// DomainSecurityGroupRuleMaterialization owns security-group rule nodes.
	DomainSecurityGroupRuleMaterialization = contractdomain.DomainSecurityGroupRuleMaterialization
	// DomainSemanticEntityMaterialization owns semantic entity materialization.
	DomainSemanticEntityMaterialization = contractdomain.DomainSemanticEntityMaterialization
	// DomainServiceCatalogCorrelation owns service-catalog correlation.
	DomainServiceCatalogCorrelation = contractdomain.DomainServiceCatalogCorrelation
	// DomainShellExecMaterialization owns shell-exec materialization.
	DomainShellExecMaterialization = contractdomain.DomainShellExecMaterialization
	// DomainSubmodulePin owns submodule pin materialization.
	DomainSubmodulePin = contractdomain.DomainSubmodulePin
	// DomainSupplyChainImpact owns supply-chain impact correlation.
	DomainSupplyChainImpact = contractdomain.DomainSupplyChainImpact
	// DomainTerraformCatalogProjection projects Terraform provider and module
	// declarations from active file facts and terraform_state_provider_binding
	// facts into PostgreSQL catalog tables (#12225).
	DomainTerraformCatalogProjection = contractdomain.DomainTerraformCatalogProjection
	// DomainTerraformStateCloudMaterialization owns exact ARN graph
	// materialization of (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)
	// edges (#12219).
	DomainTerraformStateCloudMaterialization = contractdomain.DomainTerraformStateCloudMaterialization
	// DomainGCPIAMBindingReadModel owns the gcp_iam_bindings_current read
	// model of GCP IAM policy bindings (eshu-hq/eshu#12262).
	DomainGCPIAMBindingReadModel = contractdomain.DomainGCPIAMBindingReadModel
	// DomainWorkItemReadModel owns the work_items_current read model
	// (eshu-hq/eshu#12262).
	DomainWorkItemReadModel = contractdomain.DomainWorkItemReadModel
	// DomainWorkloadCloudRelationshipMaterialization owns workload-cloud edges.
	DomainWorkloadCloudRelationshipMaterialization = contractdomain.DomainWorkloadCloudRelationshipMaterialization
	// DomainWorkloadIdentity owns workload identity resolution.
	DomainWorkloadIdentity = contractdomain.DomainWorkloadIdentity
	// DomainWorkloadMaterialization owns workload materialization.
	DomainWorkloadMaterialization = contractdomain.DomainWorkloadMaterialization
)

const (
	// DomainRepoDependency identifies repository dependency projection work.
	DomainRepoDependency = contractdomain.DomainRepoDependency
	// DomainWorkloadDependency identifies workload dependency projection work.
	DomainWorkloadDependency = contractdomain.DomainWorkloadDependency
	// DomainCodeCalls identifies code-call projection work.
	DomainCodeCalls = contractdomain.DomainCodeCalls
	// DomainSQLRelationships identifies SQL relationship projection work.
	DomainSQLRelationships = contractdomain.DomainSQLRelationships
	// DomainShellExec identifies shell-exec projection work.
	DomainShellExec = contractdomain.DomainShellExec
	// DomainInheritanceEdges identifies inheritance projection work.
	DomainInheritanceEdges = contractdomain.DomainInheritanceEdges
	// DomainDocumentationEdges identifies documentation projection work.
	DomainDocumentationEdges = contractdomain.DomainDocumentationEdges
	// DomainRationaleEdges identifies rationale projection work.
	DomainRationaleEdges = contractdomain.DomainRationaleEdges
	// DomainDeployableUnitEdges identifies deployable-unit projection work.
	DomainDeployableUnitEdges = contractdomain.DomainDeployableUnitEdges
	// DomainHandlesRoute identifies route-handler projection work.
	DomainHandlesRoute = contractdomain.DomainHandlesRoute
	// DomainRunsIn identifies runtime-placement projection work.
	DomainRunsIn = contractdomain.DomainRunsIn
	// DomainInvokesCloudAction identifies cloud-action projection work.
	DomainInvokesCloudAction = contractdomain.DomainInvokesCloudAction
	// DomainCodeownersOwnershipEdges identifies CODEOWNERS projection work.
	DomainCodeownersOwnershipEdges = contractdomain.DomainCodeownersOwnershipEdges
	// DomainSubmodulePinEdges identifies submodule-pin projection work.
	DomainSubmodulePinEdges = contractdomain.DomainSubmodulePinEdges
	// DomainSearchVectorBuild identifies search-vector build work.
	DomainSearchVectorBuild = contractdomain.DomainSearchVectorBuild
)

// ProjectionDomains aliases the Layer 0 contract: the complete set of
// reducer-owned shared/edge projection domains (moved here from
// shared_projection.go, issue #6061), the authoritative registry the
// reducer root's AllDomains uses for the capability surface inventory.
var ProjectionDomains = contractdomain.ProjectionDomains

// RationaleEvidenceSource is the evidence_source the rationale EXPLAINS edge
// family writes under, kept as its own constant (rather than the shared
// projection runner's global evidence source) because a promoted edge domain
// keeps its handler's original evidence_source (moved here from the reducer
// root's rationale_edge_materialization.go, issue #6061).
const RationaleEvidenceSource = "reducer/rationale"

// KnownDomains aliases the Layer 0 contract: the validation set in
// deterministic order.
var KnownDomains = contractdomain.KnownDomains

// ParseDomain aliases the Layer 0 contract: converts one raw string into a
// known reducer domain.
var ParseDomain = contractdomain.ParseDomain
