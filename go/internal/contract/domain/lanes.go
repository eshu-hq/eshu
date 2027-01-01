// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import "slices"

// StaticWorkerLane pairs a canonical stateless reducer worker lane name with
// its statically assigned built-in domains (#11939).
type StaticWorkerLane struct {
	Name    string
	Domains []Domain
}

var staticWorkerLanes = []StaticWorkerLane{
	{
		Name: WorkerLaneVulnImpact,
		Domains: []Domain{
			DomainAdvisoryGroupProjection,
			DomainSupplyChainImpact,
		},
	},
	{
		Name: WorkerLaneCodeSearch,
		Domains: []Domain{
			DomainCodeCallMaterialization,
			DomainCodeDrifted,
			DomainCodeFunctionSummary,
			DomainCodeImportRepoEdge,
			DomainCodeInterprocEvidence,
			DomainCodeTaintEvidence,
			DomainCodeValueFlowRefresh,
			DomainCodeownersOwnership,
			DomainDocumentationMaterialization,
			DomainEshuSearchDocument,
			DomainInheritanceMaterialization,
			DomainRationaleMaterialization,
			DomainSemanticEntityMaterialization,
			DomainShellExecMaterialization,
			DomainSQLRelationshipMaterialization,
			DomainSubmodulePin,
		},
	},
	{
		Name: WorkerLaneCloudInfra,
		Domains: []Domain{
			DomainAWSCloudImageMaterialization,
			DomainAWSCloudRuntimeDrift,
			DomainAWSRelationshipMaterialization,
			DomainAWSResourceMaterialization,
			DomainAzureRelationshipMaterialization,
			DomainAzureResourceMaterialization,
			DomainCloudAssetResolution,
			DomainCloudInventoryAdmission,
			DomainCloudResourceOwnershipCorrelation,
			DomainCloudSecurityFindingMaterialization,
			DomainCloudflareResourceMaterialization,
			DomainConfigStateDrift,
			DomainCrossplaneSatisfiedByMaterialization,
			DomainDNSRecordMaterialization,
			DomainEC2BlockDeviceKMSPostureMaterialization,
			DomainEC2InstanceIdentityMaterialization,
			DomainEC2InstanceNodeMaterialization,
			DomainEC2InternetExposureMaterialization,
			DomainEC2UsesProfileMaterialization,
			DomainGCPIAMBindingReadModel,
			DomainGCPRelationshipMaterialization,
			DomainGCPResourceMaterialization,
			DomainIAMCanAssumeMaterialization,
			DomainIAMCanPerformMaterialization,
			DomainIAMEscalationMaterialization,
			DomainIAMInstanceProfileRoleMaterialization,
			DomainKubernetesCorrelation,
			DomainKubernetesCorrelationMaterialization,
			DomainKubernetesNamespaceMaterialization,
			DomainKubernetesTopologyMaterialization,
			DomainKubernetesWorkloadMaterialization,
			DomainMultiCloudRuntimeDrift,
			DomainPlatformInfraMaterialization,
			DomainRDSPostureMaterialization,
			DomainS3ExternalPrincipalGrantMaterialization,
			DomainS3InternetExposureMaterialization,
			DomainS3LogsToMaterialization,
			DomainSecretsIAMGraphProjection,
			DomainSecretsIAMTrustChain,
			DomainSecurityGroupCidrMaterialization,
			DomainSecurityGroupReachabilityMaterialization,
			DomainSecurityGroupRuleMaterialization,
			DomainSSMHostInventoryMaterialization,
			DomainTerraformStateCloudMaterialization,
		},
	},
	{
		Name: WorkerLaneCorrelation,
		Domains: []Domain{
			DomainCICDRunCorrelation,
			DomainContainerImageIdentity,
			DomainDataLineage,
			DomainDeployableUnitCorrelation,
			DomainDeploymentMapping,
			DomainGovernance,
			DomainIncidentRepositoryCorrelation,
			DomainIncidentRoutingMaterialization,
			DomainObservabilityCoverageCorrelation,
			DomainObservabilityCoverageMaterialization,
			DomainOwnership,
			DomainPackageSourceCorrelation,
			DomainRuntimeDeclarationProjection,
			DomainSBOMAttestationAttachment,
			DomainSecurityAlertReconciliation,
			DomainServiceCatalogCorrelation,
			DomainTerraformCatalogProjection,
			DomainWorkItemReadModel,
			DomainWorkloadCloudRelationshipMaterialization,
			DomainWorkloadIdentity,
			DomainWorkloadMaterialization,
		},
	},
}

var staticDomainToLane = buildStaticDomainToLane()

func buildStaticDomainToLane() map[Domain]string {
	out := make(map[Domain]string, len(knownDomains))
	for _, lane := range StaticWorkerLanes() {
		for _, d := range lane.Domains {
			out[d] = lane.Name
		}
	}
	return out
}

// StaticWorkerLanes returns defensive copies of the four canonical static
// reducer worker lanes in deterministic order.
func StaticWorkerLanes() []StaticWorkerLane {
	out := make([]StaticWorkerLane, len(staticWorkerLanes))
	for i, lane := range staticWorkerLanes {
		out[i] = StaticWorkerLane{
			Name:    lane.Name,
			Domains: slices.Clone(lane.Domains),
		}
	}
	return out
}

func staticWorkerLane(d Domain) (string, bool) {
	lane, ok := staticDomainToLane[d]
	return lane, ok
}
