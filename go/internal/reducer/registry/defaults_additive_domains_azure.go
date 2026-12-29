// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
)

// appendAzureResourceMaterializationDomain registers the Azure cloud-resource
// node materialization domain when its handler dependencies are wired. It uses
// the provider-neutral reducercloud.CloudResourceNodeWriter so Azure resources land on the
// same canonical substrate as AWS and GCP without a new node writer.
func appendAzureResourceMaterializationDomain(
	definitions []DomainDefinition,
	handlers DefaultHandlers,
) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudResourceNodeWriter == nil {
		return definitions
	}
	azureResources := reducercloud.AzureResourceMaterializationDomainDefinition()
	azureResources.Handler = reducercloud.AzureResourceMaterializationHandler{
		FactLoader:      handlers.FactLoader,
		NodeWriter:      handlers.CloudResourceNodeWriter,
		PhasePublisher:  handlers.GraphProjectionPhasePublisher,
		PresenceWriter:  handlers.EndpointPresenceWriter,
		Instruments:     handlers.Instruments,
		NodeRetracter:   handlers.CloudResourceNodeRetracter,
		PriorGeneration: handlers.PriorGeneration,
	}
	return append(definitions, azureResources)
}

// appendAzureRelationshipMaterializationDomain registers the Azure relationship
// edge projection domain only when the explicit Azure edge writer is wired. The
// handler gates on Azure node readiness, so managedBy edges never resolve
// against uncommitted CloudResource nodes.
func appendAzureRelationshipMaterializationDomain(
	definitions []DomainDefinition,
	handlers DefaultHandlers,
) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.AzureCloudResourceEdgeWriter == nil {
		return definitions
	}
	azureRelationships := reducercloud.AzureRelationshipMaterializationDomainDefinition()
	azureRelationships.Handler = reducercloud.AzureRelationshipMaterializationHandler{
		FactLoader:           handlers.FactLoader,
		EdgeWriter:           handlers.AzureCloudResourceEdgeWriter,
		ReadinessLookup:      handlers.ReadinessLookup,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		Ledger:               handlers.ProjectedSourceLedger,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, azureRelationships)
}
