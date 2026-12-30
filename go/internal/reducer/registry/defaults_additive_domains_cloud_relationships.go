// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"log/slog"

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/ec2/instance"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/exposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/permissions"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/rds/posture"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/s3/grant"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/s3/logging"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	cloudflarecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloudflare"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	"github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	terraformcataloghandler "github.com/eshu-hq/eshu/go/internal/reducer/terraform/catalog"
	workloadinstance "github.com/eshu-hq/eshu/go/internal/reducer/workload/instance"
)

// appendCloudRelationshipAdditiveDomains registers the cloud-relationship edge
// and posture-node domains that read back committed graph state through the
// readiness lookup and prior-generation check: AWS relationships, workload-cloud
// relationships, observability-coverage edges, IAM CAN_ASSUME edges, S3 LOGS_TO
// edges, S3 external-principal grants, and RDS posture nodes. Each registration
// is gated on the fact loader plus its edge/node writer so the runtime never
// registers a domain without a durable publication path. Append order matches
// the original monolithic appendAdditiveDomainDefinitions; registration is keyed
// by Domain so order is not runtime-observable.
func appendCloudRelationshipAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	definitions = appendAWSRelationshipMaterializationDomain(definitions, handlers)
	if handlers.FactLoader != nil && handlers.CloudResourceContainerImageEdgeWriter != nil {
		awsCloudImage := cloud.ImageMaterializationDomainDefinition()
		awsCloudImage.Handler = cloud.AWSCloudImageMaterializationHandler{
			FactLoader:              handlers.FactLoader,
			EdgeWriter:              handlers.CloudResourceContainerImageEdgeWriter,
			ReadinessLookup:         handlers.ReadinessLookup,
			PriorGenerationCheck:    handlers.PriorGenerationCheck,
			ContainerImageExistence: handlers.ContainerImageExistence,
			Tracer:                  handlers.Tracer,
			Instruments:             handlers.Instruments,
		}
		definitions = append(definitions, awsCloudImage)
	}
	definitions = appendTerraformCatalogDomain(definitions, handlers)
	definitions = appendTerraformStateCloudDomain(definitions, handlers)
	definitions = appendCloudDNSMaterializationDomain(definitions, handlers)
	definitions = appendCloudflareResourceMaterializationDomain(definitions, handlers)
	definitions = appendCloudSecurityFindingMaterializationDomain(definitions, handlers)
	definitions = appendCloudResourceOwnershipCorrelationDomain(definitions, handlers)
	if handlers.FactLoader != nil && handlers.WorkloadCloudRelationshipEdgeWriter != nil {
		workloadCloud := workload.WorkloadCloudRelationshipMaterializationDomainDefinition()
		workloadCloud.Handler = workload.WorkloadCloudRelationshipMaterializationHandler{
			FactLoader:                handlers.FactLoader,
			EdgeWriter:                handlers.WorkloadCloudRelationshipEdgeWriter,
			ReadinessLookup:           handlers.ReadinessLookup,
			PriorGenerationCheck:      handlers.PriorGenerationCheck,
			WorkloadInstanceExistence: handlers.WorkloadInstanceExistence,
			ProvenanceWorkloads:       handlers.ProvenanceWorkloads,
			ProvenanceInstanceWriter:  handlers.ProvenanceInstanceWriter,
			AffectedGraph:             handlers.RefreshAffectedGraph,
			Tracer:                    handlers.Tracer,
			ReadinessWaits:            handlers.ReadinessWaits,
			Instruments:               handlers.Instruments,
			ScopeRepos:                handlers.ScopeRepos,
			WorkloadLookup:            handlers.WorkloadSiblingLookup,
			ECSDeclarationCensus:      handlers.ECSBindingDeclarationCensus,
			ECSTfstateLookup:          handlers.ECSBindingTfstateLookup,
			ECSInstanceEnvironments:   handlers.ECSBindingInstanceEnvironments,
		}
		definitions = append(definitions, workloadCloud)
	}
	if handlers.FactLoader != nil && handlers.ObservabilityCoverageEdgeWriter != nil {
		coverageEdges := coverage.MaterializationDomainDefinition()
		coverageEdges.Handler = coverage.ObservabilityCoverageMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.ObservabilityCoverageEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Ledger:               handlers.ProjectedSourceLedger,
			CrossScopeTargets:    handlers.ObservabilityCoverageCrossScopeTargets,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, coverageEdges)
	}
	if handlers.FactLoader != nil && handlers.IAMCanAssumeEdgeWriter != nil {
		iamCanAssume := permissions.AssumeMaterializationDomainDefinition()
		iamCanAssume.Handler = permissions.IAMCanAssumeMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.IAMCanAssumeEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, iamCanAssume)
	}
	definitions = appendS3LogsToMaterializationDomain(definitions, handlers)
	if handlers.FactLoader != nil && handlers.S3ExternalPrincipalGrantWriter != nil {
		s3Grant := grant.MaterializationDomainDefinition()
		s3Grant.Handler = grant.S3ExternalPrincipalGrantMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			GrantWriter:          handlers.S3ExternalPrincipalGrantWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, s3Grant)
	}
	if handlers.FactLoader != nil && handlers.RDSPostureNodeWriter != nil {
		rdsPosture := posture.MaterializationDomainDefinition()
		rdsPosture.Handler = posture.RDSPostureMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			NodeWriter:           handlers.RDSPostureNodeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, rdsPosture)
	}
	if handlers.FactLoader != nil && handlers.EC2InstanceIdentityNodeWriter != nil {
		ec2Identity := instance.IdentityMaterializationDomainDefinition()
		ec2Identity.Handler = instance.EC2InstanceIdentityMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			NodeWriter:           handlers.EC2InstanceIdentityNodeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, ec2Identity)
	}
	return definitions
}

func appendAWSRelationshipMaterializationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudResourceEdgeWriter == nil {
		return definitions
	}
	awsRelationships := reducercloud.AWSRelationshipMaterializationDomainDefinition()
	awsRelationships.Handler = reducercloud.AWSRelationshipMaterializationHandler{
		FactLoader:             handlers.FactLoader,
		EdgeWriter:             handlers.CloudResourceEdgeWriter,
		ReadinessLookup:        handlers.ReadinessLookup,
		PriorGenerationCheck:   handlers.PriorGenerationCheck,
		Ledger:                 handlers.ProjectedSourceLedger,
		Tracer:                 handlers.Tracer,
		Instruments:            handlers.Instruments,
		CrossScopeTargets:      handlers.AWSRelationshipCrossScopeTargets,
		GlobalExposureTargets:  handlers.GlobalExposureTargets,
		CloudflareWAF:          handlers.CloudflareWAF,
		ReadinessWaits:         handlers.ReadinessWaits,
		Logger:                 handlers.CrossScopeReadinessLogger,
		IndirectExposureWriter: exposure.WithPostureExposureProjection(handlers.IndirectExposureWriter, handlers.CloudPostureExposureProjector),
		ToxicCombinationWriter: handlers.ToxicCombinationWriter,
	}
	return append(definitions, awsRelationships)
}

func appendCloudDNSMaterializationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.DNSRecordStore == nil {
		return definitions
	}
	dnsDef := dnscloud.MaterializationDomainDefinition()
	dnsDef.Handler = dnscloud.Handler{
		FactLoader:           handlers.FactLoader,
		Store:                handlers.DNSRecordStore,
		GraphWriter:          handlers.DNSRecordGraphWriter,
		ReadinessLookup:      handlers.ReadinessLookup,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		ReadinessWaits:       handlers.ReadinessWaits,
		Logger:               handlers.CrossScopeReadinessLogger,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, dnsDef)
}

func appendTerraformStateCloudDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.AppliedAsEdgeWriter == nil || handlers.TerraformStateCloudARNLookup == nil {
		return definitions
	}
	tfstateCloud := tfstatecloud.MaterializationDomainDefinition()
	var targetExistence tfstatecloud.TargetNodeExistenceLookup
	if lookup, ok := handlers.TerraformStateNodeExistence.(tfstatecloud.TargetNodeExistenceLookup); ok {
		targetExistence = lookup
	}
	tfstateCloud.Handler = tfstatecloud.Handler{
		FactLoader:           handlers.FactLoader,
		StateARNLookup:       handlers.TerraformStateCloudARNLookup,
		StateNodeExistence:   handlers.TerraformStateNodeExistence,
		EdgeWriter:           handlers.AppliedAsEdgeWriter,
		CrossStackLookup:     handlers.TerraformStateCrossStackLookup,
		TargetNodeExistence:  targetExistence,
		CrossStackEdgeWriter: handlers.TerraformStateCrossStackEdgeWriter,
		ReadinessLookup:      handlers.ReadinessLookup,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, tfstateCloud)
}

func appendS3LogsToMaterializationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.S3LogsToEdgeWriter == nil {
		return definitions
	}
	s3LogsTo := logging.MaterializationDomainDefinition()
	s3LogsTo.Handler = logging.S3LogsToMaterializationHandler{
		FactLoader:           handlers.FactLoader,
		EdgeWriter:           handlers.S3LogsToEdgeWriter,
		UnifiedWriter:        handlers.UnifiedLogsToWriter,
		ReadinessLookup:      handlers.ReadinessLookup,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, s3LogsTo)
}

func appendCloudflareResourceMaterializationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudResourceNodeWriter == nil || handlers.CloudflareGraphWriter == nil || handlers.CloudflareOriginLookup == nil {
		return definitions
	}
	cfDef := cloudflarecloud.MaterializationDomainDefinition()
	cfDef.Handler = cloudflarecloud.Handler{
		FactLoader:           handlers.FactLoader,
		OriginLookup:         handlers.CloudflareOriginLookup,
		NodeWriter:           handlers.CloudResourceNodeWriter,
		GraphWriter:          handlers.CloudflareGraphWriter,
		PhasePublisher:       handlers.GraphProjectionPhasePublisher,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		NodeRetracter:        handlers.CloudResourceNodeRetracter,
		PriorGeneration:      handlers.PriorGeneration,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, cfDef)
}

func appendCloudSecurityFindingMaterializationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudSecurityFindingGraphWriter == nil {
		return definitions
	}
	def := cloudsecurityfinding.MaterializationDomainDefinition()
	findingHandler := cloudsecurityfinding.Handler{
		FactLoader:                   handlers.FactLoader,
		ResourceLookup:               handlers.CloudSecurityFindingResourceLookup,
		GraphWriter:                  handlers.CloudSecurityFindingGraphWriter,
		DelegatedAdminAccounts:       handlers.CloudSecurityFindingDelegatedAdminAccounts,
		PriorGenerationCheck:         handlers.PriorGenerationCheck,
		PostureStore:                 handlers.CloudPostureStore,
		SnapshotStore:                handlers.CloudPostureSnapshotStore,
		FindingStore:                 handlers.CloudPostureFindingStore,
		TrustedAdvisorChecksStore:    handlers.CloudPostureTrustedAdvisorChecksStore,
		TrustedAdvisorResourcesStore: handlers.CloudPostureTrustedAdvisorResourcesStore,
		AccountMetadataStore:         handlers.CloudPostureAccountMetadataStore,
		PostureExposureProjector:     handlers.CloudPostureExposureProjector,
		Tracer:                       handlers.Tracer,
		Instruments:                  handlers.Instruments,
	}
	if handlers.IncidentFindingProjector != nil {
		findingHandler.IncidentCorrelation = handlers.IncidentFindingProjector
	}
	def.Handler = findingHandler
	return append(definitions, def)
}

func appendCloudResourceOwnershipCorrelationDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudResourceOwnershipEdgeWriter == nil {
		return definitions
	}
	def := cloudownership.DomainDefinition()
	def.Handler = cloudownership.Handler{
		FactLoader:         handlers.FactLoader,
		EdgeWriter:         handlers.CloudResourceOwnershipEdgeWriter,
		WorkflowLookup:     handlers.CloudResourceOwnershipWorkflowLookup,
		EvidenceReader:     handlers.CloudResourceOwnershipEvidenceReader,
		DeployTargetLookup: handlers.CloudResourceOwnershipDeployTargetLookup,
		ReadinessLookup:    handlers.ReadinessLookup,
		Tracer:             handlers.Tracer,
		Instruments:        handlers.Instruments,
	}
	return append(definitions, def)
}

func appendTerraformCatalogDomain(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.TerraformCatalogWriter == nil {
		return definitions
	}
	tfCatalog := terraformcataloghandler.Handler{
		Facts:           handlers.FactLoader,
		Store:           handlers.TerraformCatalogWriter,
		BackendResolver: handlers.TerraformBackendResolver,
		Instruments:     handlers.Instruments,
		Logger:          handlers.DriftLogger,
	}
	return append(definitions, tfCatalog.Definition())
}

// CrossScopeHandlers groups the adapters for reducer domains whose inputs span
// scopes: the #5709 producer-readiness floor and the #6785 commit-first
// readiness wait of the CAN_PERFORM and USES edge handlers. Every member is
// optional; nil keeps the pre-wiring behavior documented on each field.
type CrossScopeHandlers struct {
	// crossscope.ProducerReadiness gates the #5709 cross-scope readiness floor.
	// Optional: nil means "no floor", not "not ready". A deployment that has
	// not wired it keeps the pre-#5709 behaviour of committing whatever the
	// cross-scope load resolved, rather than stranding every consumer.
	CrossScopeProducerReadiness scope.ProducerReadiness

	// IAMCanPerformCrossScopeTargets resolves exact CAN_PERFORM targets from
	// sibling AWS scopes of the account (#6785). Nil keeps resolution same-scope.
	IAMCanPerformCrossScopeTargets permissions.CrossScopeTargetLoader
	// AWSRelationshipCrossScopeTargets resolves sibling same-(account_id, region) CloudResource targets (#12221).
	AWSRelationshipCrossScopeTargets join.SiblingTargetLoader
	// ObservabilityCoverageCrossScopeTargets resolves sibling same-(account_id,
	// region) aws_resource targets for alarm dimension keys so cloudwatch-slice
	// coverage classifies and materializes across service slices (#12977). Nil
	// keeps both coverage handlers single-scope.
	ObservabilityCoverageCrossScopeTargets join.SiblingTargetLoader
	// GlobalExposureTargets resolves committed aws-global CloudFront/WAFv2 targets for Phase 2 indirect exposure (#12305).
	GlobalExposureTargets join.GlobalExposureTargetLoader
	// CloudflareWAF resolves active cloudflare_waf_ruleset facts for CloudFront edge WAF evaluation (#12305).
	CloudflareWAF join.CloudflareWAFLoader
	// WorkloadInstanceExistence lets the USES handler wait for WorkloadInstance endpoints (#6785).
	WorkloadInstanceExistence workloadinstance.ExistenceLookup
	// ProvenanceWorkloads resolves corroborated ECS services and Lambda functions (#12221).
	ProvenanceWorkloads workloadinstance.ProvenanceWorkloadLookup
	// ProvenanceInstanceWriter persists and retracts provenance WorkloadInstance nodes (#12221).
	ProvenanceInstanceWriter workloadinstance.ProvenanceInstanceWriter
	// ReadinessWaits is the (scope, domain) ledger both #6785 handlers anchor on.
	ReadinessWaits scope.ReadinessWaitLedger
	// CrossScopeReadinessLogger logs cross-scope readiness deferrals; nil disables.
	CrossScopeReadinessLogger *slog.Logger
}
