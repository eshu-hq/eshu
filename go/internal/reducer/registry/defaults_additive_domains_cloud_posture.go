// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2blockkms"
	"github.com/eshu-hq/eshu/go/internal/reducer/ec2usesprofile"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamescalation"
	"github.com/eshu-hq/eshu/go/internal/reducer/iaminstprofile"
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
)

// appendCloudPostureEdgeAdditiveDomains registers the remaining cloud posture
// and IAM-action edge/node domains that read back committed graph state through
// the readiness lookup and prior-generation check: EC2 uses-profile edges, IAM
// instance-profile-role edges, EC2 block-device KMS posture nodes, S3 and EC2
// internet-exposure nodes, kubernetes correlation edges, IAM escalation edges,
// and IAM CAN_PERFORM edges. Each registration is gated on the fact loader plus
// its edge/node writer so the runtime never registers a domain without a durable
// publication path. Append order matches the original monolithic
// appendAdditiveDomainDefinitions; registration is keyed by Domain so order is
// not runtime-observable.
func appendCloudPostureEdgeAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader != nil && handlers.EC2UsesProfileEdgeWriter != nil {
		ec2UsesProfile := ec2usesprofile.MaterializationDomainDefinition()
		ec2UsesProfile.Handler = ec2usesprofile.EC2UsesProfileMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.EC2UsesProfileEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, ec2UsesProfile)
	}
	if handlers.FactLoader != nil && handlers.IAMInstanceProfileRoleEdgeWriter != nil {
		profileRole := iaminstprofile.MaterializationDomainDefinition()
		profileRole.Handler = iaminstprofile.IAMInstanceProfileRoleMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.IAMInstanceProfileRoleEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, profileRole)
	}
	if handlers.FactLoader != nil && handlers.EC2BlockDeviceKMSPostureNodeWriter != nil {
		ec2BlockDeviceKMS := ec2blockkms.MaterializationDomainDefinition()
		ec2BlockDeviceKMS.Handler = ec2blockkms.EC2BlockDeviceKMSPostureMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			NodeWriter:           handlers.EC2BlockDeviceKMSPostureNodeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, ec2BlockDeviceKMS)
	}
	if handlers.FactLoader != nil && handlers.S3InternetExposureNodeWriter != nil {
		s3Exposure := internetexposure.S3InternetExposureMaterializationDomainDefinition()
		s3Exposure.Handler = internetexposure.S3InternetExposureMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			NodeWriter:           handlers.S3InternetExposureNodeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, s3Exposure)
	}
	if handlers.FactLoader != nil && handlers.EC2InternetExposureNodeWriter != nil {
		ec2Exposure := internetexposure.EC2InternetExposureMaterializationDomainDefinition()
		ec2Exposure.Handler = internetexposure.EC2InternetExposureMaterializationHandler{
			FactLoader:               handlers.FactLoader,
			NodeWriter:               handlers.EC2InternetExposureNodeWriter,
			ReadinessLookup:          handlers.ReadinessLookup,
			PriorGenerationCheck:     handlers.PriorGenerationCheck,
			PostureExposureProjector: handlers.CloudPostureExposureProjector,
			Tracer:                   handlers.Tracer,
			Instruments:              handlers.Instruments,
		}
		definitions = append(definitions, ec2Exposure)
	}
	if handlers.FactLoader != nil && handlers.KubernetesCorrelationEdgeWriter != nil {
		kubernetesEdges := kubernetescorrelation.KubernetesCorrelationMaterializationDomainDefinition()
		kubernetesEdges.Handler = kubernetescorrelation.KubernetesCorrelationMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			EdgeWriter:           handlers.KubernetesCorrelationEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			ReopenEpochRecorder:  handlers.KubernetesCorrelationReopenRecorder,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, kubernetesEdges)
	}
	if handlers.FactLoader != nil && handlers.KubernetesTopologyWriter != nil {
		kubernetesTopology := kubernetestopology.DomainDefinition()
		kubernetesTopology.Handler = kubernetestopology.Handler{
			FactLoader:         handlers.FactLoader,
			Writer:             handlers.KubernetesTopologyWriter,
			ReadinessLookup:    handlers.ReadinessLookup,
			BridgeDependencies: handlers.KubernetesTopologyBridges,
			Tracer:             handlers.Tracer,
			Instruments:        handlers.Instruments,
		}
		definitions = append(definitions, kubernetesTopology)
	}
	if handlers.FactLoader != nil && handlers.IAMEscalationEdgeWriter != nil {
		iamEscalation := iamescalation.MaterializationDomainDefinition()
		iamEscalation.Handler = iamescalation.IAMEscalationMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			Writer:               handlers.IAMEscalationEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, iamEscalation)
	}
	if handlers.FactLoader != nil && handlers.IAMCanPerformEdgeWriter != nil {
		iamCanPerform := iamcan.PerformMaterializationDomainDefinition()
		iamCanPerform.Handler = iamcan.IAMCanPerformMaterializationHandler{
			FactLoader:           handlers.FactLoader,
			Writer:               handlers.IAMCanPerformEdgeWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			CrossScopeTargets:    handlers.IAMCanPerformCrossScopeTargets,
			AffectedGraph:        handlers.RefreshAffectedGraph,
			ReadinessWaits:       handlers.ReadinessWaits,
			BroadGrantWriter:     handlers.IAMBroadGrantWriter,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, iamCanPerform)
	}
	return definitions
}
