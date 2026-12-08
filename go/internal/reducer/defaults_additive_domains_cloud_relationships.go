// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	dnscloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/dns"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2instance"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
	"github.com/eshu-hq/eshu/go/internal/reducer/rdsposture"
	"github.com/eshu-hq/eshu/go/internal/reducer/s3grant"
	"github.com/eshu-hq/eshu/go/internal/reducer/s3logsto"
	terraformcataloghandler "github.com/eshu-hq/eshu/go/internal/reducer/terraform/catalog"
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
		awsCloudImage := awscloud.ImageMaterializationDomainDefinition()
		awsCloudImage.Handler = awscloud.AWSCloudImageMaterializationHandler{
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
	if handlers.FactLoader != nil && handlers.TerraformCatalogWriter != nil {
		tfCatalog := terraformcataloghandler.Handler{
			Facts:           handlers.FactLoader,
			Store:           handlers.TerraformCatalogWriter,
			BackendResolver: handlers.TerraformBackendResolver,
			Instruments:     handlers.Instruments,
			Logger:          handlers.DriftLogger,
		}
		definitions = append(definitions, tfCatalog.Definition())
	}
	if handlers.FactLoader != nil && handlers.AppliedAsEdgeWriter != nil && handlers.TerraformStateCloudARNLookup != nil {
		tfstateCloud := tfstatecloud.MaterializationDomainDefinition()
		tfstateCloud.Handler = tfstatecloud.Handler{
			FactLoader:           handlers.FactLoader,
			StateARNLookup:       handlers.TerraformStateCloudARNLookup,
			StateNodeExistence:   handlers.TerraformStateNodeExistence,
			EdgeWriter:           handlers.AppliedAsEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, tfstateCloud)
	}
	definitions = appendCloudDNSMaterializationDomain(definitions, handlers)
	if handlers.FactLoader != nil && handlers.WorkloadCloudRelationshipEdgeWriter != nil {
		workloadCloud := workloadCloudRelationshipMaterializationDomainDefinition()
		workloadCloud.Handler = WorkloadCloudRelationshipMaterializationHandler{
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
		coverageEdges := obscoverage.MaterializationDomainDefinition()
		coverageEdges.Handler = obscoverage.ObservabilityCoverageMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.ObservabilityCoverageEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Ledger:               handlers.ProjectedSourceLedger,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, coverageEdges)
	}
	if handlers.FactLoader != nil && handlers.IAMCanAssumeEdgeWriter != nil {
		iamCanAssume := iamcan.AssumeMaterializationDomainDefinition()
		iamCanAssume.Handler = iamcan.IAMCanAssumeMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.IAMCanAssumeEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, iamCanAssume)
	}
	if handlers.FactLoader != nil && handlers.S3LogsToEdgeWriter != nil {
		s3LogsTo := s3logsto.MaterializationDomainDefinition()
		s3LogsTo.Handler = s3logsto.S3LogsToMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.S3LogsToEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, s3LogsTo)
	}
	if handlers.FactLoader != nil && handlers.S3ExternalPrincipalGrantWriter != nil {
		s3Grant := s3grant.MaterializationDomainDefinition()
		s3Grant.Handler = s3grant.S3ExternalPrincipalGrantMaterializationHandler{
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
		rdsPosture := rdsposture.MaterializationDomainDefinition()
		rdsPosture.Handler = rdsposture.RDSPostureMaterializationHandler{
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
		ec2Identity := ec2instance.IdentityMaterializationDomainDefinition()
		ec2Identity.Handler = ec2instance.EC2InstanceIdentityMaterializationHandler{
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
	awsRelationships := awsRelationshipMaterializationDomainDefinition()
	awsRelationships.Handler = AWSRelationshipMaterializationHandler{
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
		IndirectExposureWriter: handlers.IndirectExposureWriter,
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
