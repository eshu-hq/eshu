// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/exposure"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/escalation"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/permissions"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
)

// appendCloudPostureEdgeAdditiveDomains registers the remaining cloud posture
// and IAM-action edge/node domains that read back committed graph state through
// the readiness lookup and prior-generation check: S3 and EC2 internet-exposure
// nodes, kubernetes correlation edges, kubernetes topology, IAM escalation
// edges, and IAM CAN_PERFORM edges. (The EC2 uses-profile, IAM
// instance-profile-role, and EC2 block-device KMS posture domains now register
// through appendRulePackDomains via embedded correlation-pack/v1 YAML packs.)
// Each registration is gated on the fact loader plus its edge/node writer so
// the runtime never registers a domain without a durable publication path.
func appendCloudPostureEdgeAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader != nil && handlers.S3InternetExposureNodeWriter != nil {
		s3Exposure := exposure.S3InternetExposureMaterializationDomainDefinition()
		s3Exposure.Handler = exposure.S3InternetExposureMaterializationHandler{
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
		ec2Exposure := exposure.EC2InternetExposureMaterializationDomainDefinition()
		ec2Exposure.Handler = exposure.EC2InternetExposureMaterializationHandler{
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
		kubernetesEdges := correlation.KubernetesCorrelationMaterializationDomainDefinition()
		kubernetesEdges.Handler = correlation.KubernetesCorrelationMaterializationHandler{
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
		iamEscalation := escalation.MaterializationDomainDefinition()
		iamEscalation.Handler = escalation.IAMEscalationMaterializationHandler{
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
		iamCanPerform := permissions.PerformMaterializationDomainDefinition()
		iamCanPerform.Handler = permissions.IAMCanPerformMaterializationHandler{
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
