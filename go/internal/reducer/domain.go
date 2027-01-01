// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"sort"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// knownDomains is the static built-in domain snapshot taken at init. Domains
// registered from rule-pack manifests are visible through
// reducercontract.KnownDomains, which AllDomains reads at call time.
var knownDomains = knownDomainSet()

func knownDomainSet() map[reducercontract.Domain]struct{} {
	domains := reducercontract.KnownDomains()
	set := make(map[reducercontract.Domain]struct{}, len(domains))
	for _, domain := range domains {
		set[domain] = struct{}{}
	}
	return set
}

// AllDomains returns every reducer-owned domain sorted lexicographically: the
// claim/materialization domains in knownDomains plus the shared/edge projection
// domains in allProjectionDomains. It is the single source of truth for tooling
// that must enumerate the full domain set (the capability surface inventory and
// its drift gate), so a domain added to either registry automatically appears in
// the inventory and cannot drain truth without being tracked. Duplicates across
// the two registries collapse to one entry.
func AllDomains() []reducercontract.Domain {
	known := reducercontract.KnownDomains()
	set := make(map[reducercontract.Domain]struct{}, len(known))
	for _, domain := range known {
		set[domain] = struct{}{}
	}
	for _, domain := range reducercontract.ProjectionDomains() {
		set[domain] = struct{}{}
	}
	domains := make([]reducercontract.Domain, 0, len(set))
	for domain := range set {
		domains = append(domains, domain)
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i] < domains[j] })
	return domains
}

// ParseDomain converts one raw string into a known reducer domain.
func ParseDomain(raw string) (reducercontract.Domain, error) {
	return reducercontract.ParseDomain(raw)
}

// Re-exported AWS EC2/IAM/S3 domain identifiers from [reducercontract]; full
// domain contracts live in aws/ec2/instance, aws/ec2/profile,
// aws/iam/instance/profile, and aws/s3/grant.
const (
	DomainEC2InstanceIdentityMaterialization      = reducercontract.DomainEC2InstanceIdentityMaterialization
	DomainEC2UsesProfileMaterialization           = reducercontract.DomainEC2UsesProfileMaterialization
	DomainIAMInstanceProfileRoleMaterialization   = reducercontract.DomainIAMInstanceProfileRoleMaterialization
	DomainS3ExternalPrincipalGrantMaterialization = reducercontract.DomainS3ExternalPrincipalGrantMaterialization
)

const (
	// WorkerLaneVulnImpact is the canonical stateless worker lane for
	// vulnerability-impact and advisory-group projection work (#11939).
	WorkerLaneVulnImpact = contractdomain.WorkerLaneVulnImpact
	// WorkerLaneCodeSearch is the canonical stateless worker lane for code
	// graph, documentation, rationale, and search-document work (#11939).
	WorkerLaneCodeSearch = contractdomain.WorkerLaneCodeSearch
	// WorkerLaneCloudInfra is the canonical stateless worker lane for cloud
	// resource, IAM, posture, Kubernetes, and runtime drift work (#11939).
	WorkerLaneCloudInfra = contractdomain.WorkerLaneCloudInfra
	// WorkerLaneCorrelation is the canonical stateless worker lane for
	// workload, deployment, service-catalog, package, CI/CD, incident, and
	// observability correlation work (#11939).
	WorkerLaneCorrelation = contractdomain.WorkerLaneCorrelation
)

// WorkerLane identifies one canonical stateless reducer worker lane and the
// disjoint subset of fact_work_items domains it claims (#11939).
type WorkerLane struct {
	// Name is the canonical Deployment/lane identifier (for example
	// "reducer-vuln-impact").
	Name string
	// Domains lists the sorted, deduplicated fact_work_items domains assigned
	// to this lane for ESHU_REDUCER_CLAIM_DOMAINS.
	Domains []reducercontract.Domain
}

var canonicalWorkerLanes = []WorkerLane{
	{
		Name: WorkerLaneVulnImpact,
		Domains: []reducercontract.Domain{
			reducercontract.DomainAdvisoryGroupProjection,
			reducercontract.DomainSupplyChainImpact,
		},
	},
	{
		Name: WorkerLaneCodeSearch,
		Domains: []reducercontract.Domain{
			reducercontract.DomainCodeCallMaterialization,
			reducercontract.DomainCodeDrifted,
			reducercontract.DomainCodeFunctionSummary,
			reducercontract.DomainCodeImportRepoEdge,
			reducercontract.DomainCodeInterprocEvidence,
			reducercontract.DomainCodeTaintEvidence,
			reducercontract.DomainCodeValueFlowRefresh,
			reducercontract.DomainCodeownersOwnership,
			reducercontract.DomainDocumentationMaterialization,
			reducercontract.DomainEshuSearchDocument,
			reducercontract.DomainInheritanceMaterialization,
			reducercontract.DomainRationaleMaterialization,
			reducercontract.DomainSemanticEntityMaterialization,
			reducercontract.DomainShellExecMaterialization,
			reducercontract.DomainSQLRelationshipMaterialization,
			reducercontract.DomainSubmodulePin,
		},
	},
	{
		Name: WorkerLaneCloudInfra,
		Domains: []reducercontract.Domain{
			reducercontract.DomainAWSCloudImageMaterialization,
			reducercontract.DomainAWSCloudRuntimeDrift,
			reducercontract.DomainAWSRelationshipMaterialization,
			reducercontract.DomainAWSResourceMaterialization,
			reducercontract.DomainAzureRelationshipMaterialization,
			reducercontract.DomainAzureResourceMaterialization,
			reducercontract.DomainCloudAssetResolution,
			reducercontract.DomainCloudInventoryAdmission,
			reducercontract.DomainCloudResourceOwnershipCorrelation,
			reducercontract.DomainCloudSecurityFindingMaterialization,
			reducercontract.DomainCloudflareResourceMaterialization,
			reducercontract.DomainConfigStateDrift,
			reducercontract.DomainCrossplaneSatisfiedByMaterialization,
			reducercontract.DomainDNSRecordMaterialization,
			reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization,
			reducercontract.DomainEC2InstanceIdentityMaterialization,
			reducercontract.DomainEC2InstanceNodeMaterialization,
			reducercontract.DomainEC2InternetExposureMaterialization,
			reducercontract.DomainEC2UsesProfileMaterialization,
			reducercontract.DomainGCPIAMBindingReadModel,
			reducercontract.DomainGCPRelationshipMaterialization,
			reducercontract.DomainGCPResourceMaterialization,
			reducercontract.DomainIAMCanAssumeMaterialization,
			reducercontract.DomainIAMCanPerformMaterialization,
			reducercontract.DomainIAMEscalationMaterialization,
			reducercontract.DomainIAMInstanceProfileRoleMaterialization,
			reducercontract.DomainKubernetesCorrelation,
			reducercontract.DomainKubernetesCorrelationMaterialization,
			reducercontract.DomainKubernetesNamespaceMaterialization,
			reducercontract.DomainKubernetesTopologyMaterialization,
			reducercontract.DomainKubernetesWorkloadMaterialization,
			reducercontract.DomainMultiCloudRuntimeDrift,
			reducercontract.DomainPlatformInfraMaterialization,
			reducercontract.DomainRDSPostureMaterialization,
			reducercontract.DomainS3ExternalPrincipalGrantMaterialization,
			reducercontract.DomainS3InternetExposureMaterialization,
			reducercontract.DomainS3LogsToMaterialization,
			reducercontract.DomainSecretsIAMGraphProjection,
			reducercontract.DomainSecretsIAMTrustChain,
			reducercontract.DomainSecurityGroupCidrMaterialization,
			reducercontract.DomainSecurityGroupReachabilityMaterialization,
			reducercontract.DomainSecurityGroupRuleMaterialization,
			reducercontract.DomainSSMHostInventoryMaterialization,
			reducercontract.DomainTerraformStateCloudMaterialization,
		},
	},
	{
		Name: WorkerLaneCorrelation,
		Domains: []reducercontract.Domain{
			reducercontract.DomainCICDRunCorrelation,
			reducercontract.DomainContainerImageIdentity,
			reducercontract.DomainDataLineage,
			reducercontract.DomainDeployableUnitCorrelation,
			reducercontract.DomainDeploymentMapping,
			reducercontract.DomainGovernance,
			reducercontract.DomainIncidentRepositoryCorrelation,
			reducercontract.DomainIncidentRoutingMaterialization,
			reducercontract.DomainObservabilityCoverageCorrelation,
			reducercontract.DomainObservabilityCoverageMaterialization,
			reducercontract.DomainOwnership,
			reducercontract.DomainPackageSourceCorrelation,
			reducercontract.DomainRuntimeDeclarationProjection,
			reducercontract.DomainSBOMAttestationAttachment,
			reducercontract.DomainSecurityAlertReconciliation,
			reducercontract.DomainServiceCatalogCorrelation,
			reducercontract.DomainTerraformCatalogProjection,
			reducercontract.DomainWorkItemReadModel,
			reducercontract.DomainWorkloadCloudRelationshipMaterialization,
			reducercontract.DomainWorkloadIdentity,
			reducercontract.DomainWorkloadMaterialization,
		},
	},
}

// CanonicalWorkerLanes returns the four canonical stateless reducer worker
// lanes in deterministic order (#11939). Their domain slices partition
// reducercontract.KnownDomains() into four pairwise-disjoint subsets with
// zero overlap with reducercontract.ProjectionDomains() or
// reducercontract.DomainSearchVectorBuild. Each call returns fresh slice
// copies so callers cannot mutate the catalog. Domains registered from
// validated rule-pack manifests (contractdomain.RegisterRulePackDomain) are
// merged into the lane their manifest names, so registering a manifest adds the
// pack domain to that lane in code. Deploying it is a separate step: the domain
// must also be listed in the same lane's domains in the Helm values or deploy
// overlay (rendered as ESHU_REDUCER_CLAIM_DOMAINS), which
// TestHelmReducerFourPlusOneValuesParityWithCanonicalLanes checks one to one.
func CanonicalWorkerLanes() []WorkerLane {
	packDomains := contractdomain.RulePackDomainsByLane()
	lanes := make([]WorkerLane, len(canonicalWorkerLanes))
	for i, lane := range canonicalWorkerLanes {
		extra := packDomains[lane.Name]
		domains := make([]reducercontract.Domain, len(lane.Domains), len(lane.Domains)+len(extra))
		copy(domains, lane.Domains)
		domains = append(domains, extra...)
		sort.Slice(domains, func(a, b int) bool { return domains[a] < domains[b] })
		lanes[i] = WorkerLane{
			Name:    lane.Name,
			Domains: domains,
		}
	}
	return lanes
}
