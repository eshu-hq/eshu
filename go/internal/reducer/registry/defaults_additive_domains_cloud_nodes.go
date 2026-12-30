// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/ec2/instance"
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

// appendCloudResourceNodeAdditiveDomains registers the cloud-resource node
// materialization domains and delegates to the per-provider node/relationship
// and security-group helpers, preserving the exact registration order of the
// original monolithic appendAdditiveDomainDefinitions: AWS resource nodes, the
// GCP and Azure resource/relationship domains, EC2 instance nodes, kubernetes
// workload nodes, kubernetes namespace nodes (issue #5434), and the
// security-group endpoint/reachability domains. Each
// inline registration is gated on the fact loader plus its node writer so the
// runtime never registers a domain without a durable publication path.
// Registration is keyed by Domain, so the append order is not runtime-observable.
func appendCloudResourceNodeAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader != nil && handlers.CloudResourceNodeWriter != nil {
		awsResources := reducercloud.AWSResourceMaterializationDomainDefinition()
		awsResources.Handler = reducercloud.AWSResourceMaterializationHandler{
			FactLoader:      handlers.FactLoader,
			NodeWriter:      handlers.CloudResourceNodeWriter,
			AffectedGraph:   handlers.RefreshAffectedGraph,
			PhasePublisher:  handlers.GraphProjectionPhasePublisher,
			PresenceWriter:  handlers.EndpointPresenceWriter,
			Instruments:     handlers.Instruments,
			Tracer:          handlers.Tracer,
			NodeRetracter:   handlers.CloudResourceNodeRetracter,
			PriorGeneration: handlers.PriorGeneration,
		}
		definitions = append(definitions, awsResources)
	}
	definitions = appendGCPResourceMaterializationDomain(definitions, handlers)
	definitions = appendGCPRelationshipMaterializationDomain(definitions, handlers)
	definitions = appendGCPIAMBindingReadModelDomain(definitions, handlers)
	definitions = appendAzureResourceMaterializationDomain(definitions, handlers)
	definitions = appendAzureRelationshipMaterializationDomain(definitions, handlers)
	if handlers.FactLoader != nil && handlers.EC2InstanceNodeWriter != nil {
		ec2Instances := instance.NodeMaterializationDomainDefinition()
		ec2Instances.Handler = instance.EC2InstanceNodeMaterializationHandler{
			FactLoader:      handlers.FactLoader,
			NodeWriter:      handlers.EC2InstanceNodeWriter,
			PhasePublisher:  handlers.GraphProjectionPhasePublisher,
			Instruments:     handlers.Instruments,
			NodeRetracter:   handlers.EC2InstanceNodeRetracter,
			PriorGeneration: handlers.PriorGeneration,
		}
		definitions = append(definitions, ec2Instances)
	}
	if handlers.FactLoader != nil && handlers.KubernetesWorkloadNodeWriter != nil {
		kubernetesWorkloads := reducercorr.KubernetesWorkloadMaterializationDomainDefinition()
		kubernetesWorkloads.Handler = reducercorr.KubernetesWorkloadMaterializationHandler{
			FactLoader:     handlers.FactLoader,
			NodeWriter:     handlers.KubernetesWorkloadNodeWriter,
			PhasePublisher: handlers.GraphProjectionPhasePublisher,
			PresenceWriter: handlers.EndpointPresenceWriter,
			Instruments:    handlers.Instruments,
		}
		definitions = append(definitions, kubernetesWorkloads)
	}
	if handlers.FactLoader != nil && handlers.KubernetesNamespaceNodeWriter != nil {
		kubernetesNamespaces := reducercorr.KubernetesNamespaceMaterializationDomainDefinition()
		kubernetesNamespaces.Handler = reducercorr.KubernetesNamespaceMaterializationHandler{
			FactLoader:       handlers.FactLoader,
			NodeWriter:       handlers.KubernetesNamespaceNodeWriter,
			Instruments:      handlers.Instruments,
			ObjectsProjector: handlers.KubernetesLiveObjectsProjector,
		}
		definitions = append(definitions, kubernetesNamespaces)
	}
	definitions = appendSecurityGroupEndpointDomain(definitions, handlers)
	definitions = appendSecurityGroupReachabilityDomains(definitions, handlers)
	return definitions
}
