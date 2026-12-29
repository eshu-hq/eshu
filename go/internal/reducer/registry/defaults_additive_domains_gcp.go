// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	gcpiam "github.com/eshu-hq/eshu/go/internal/reducer/gcp/iam"
)

// appendGCPResourceMaterializationDomain registers the GCP cloud-resource node
// materialization domain when its handler dependencies are wired. It reuses the
// provider-neutral reducercloud.CloudResourceNodeWriter the AWS path already wires, so GCP
// resources land as canonical CloudResource graph nodes without a new writer.
// The registration is gated (additive) so a deployment without the node writer
// never enqueues intents that would silently drop (issue #2358).
func appendGCPResourceMaterializationDomain(
	definitions []DomainDefinition,
	handlers DefaultHandlers,
) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.CloudResourceNodeWriter == nil {
		return definitions
	}
	gcpResources := reducercloud.GCPResourceMaterializationDomainDefinition()
	gcpResources.Handler = reducercloud.GCPResourceMaterializationHandler{
		FactLoader:      handlers.FactLoader,
		NodeWriter:      handlers.CloudResourceNodeWriter,
		PhasePublisher:  handlers.GraphProjectionPhasePublisher,
		PresenceWriter:  handlers.EndpointPresenceWriter,
		Instruments:     handlers.Instruments,
		NodeRetracter:   handlers.CloudResourceNodeRetracter,
		PriorGeneration: handlers.PriorGeneration,
	}
	return append(definitions, gcpResources)
}

// appendGCPRelationshipMaterializationDomain registers the GCP relationship edge
// projection domain when its handler dependencies are wired. The handler gates
// on the GCP node canonical-nodes phase via ReadinessLookup so edges never
// resolve against uncommitted GCP nodes. The registration is gated (additive) so
// a deployment without the GCP edge writer never enqueues intents that would
// silently drop (issue #2348).
func appendGCPRelationshipMaterializationDomain(
	definitions []DomainDefinition,
	handlers DefaultHandlers,
) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.GCPCloudResourceEdgeWriter == nil {
		return definitions
	}
	gcpRelationships := reducercloud.GCPRelationshipMaterializationDomainDefinition()
	gcpRelationships.Handler = reducercloud.GCPRelationshipMaterializationHandler{
		FactLoader:           handlers.FactLoader,
		EdgeWriter:           handlers.GCPCloudResourceEdgeWriter,
		ReadinessLookup:      handlers.ReadinessLookup,
		PriorGenerationCheck: handlers.PriorGenerationCheck,
		Ledger:               handlers.ProjectedSourceLedger,
		Tracer:               handlers.Tracer,
		Instruments:          handlers.Instruments,
	}
	return append(definitions, gcpRelationships)
}

// appendGCPIAMBindingReadModelDomain registers the gcp_iam_binding_read_model
// domain when the fact loader and the gcp_iam_bindings_current store are both
// wired (#12262). The registration is gated (additive) so a deployment
// without the store never enqueues intents that would silently drop.
func appendGCPIAMBindingReadModelDomain(
	definitions []DomainDefinition,
	handlers DefaultHandlers,
) []DomainDefinition {
	if handlers.FactLoader == nil || handlers.GCPIAMBindingReadModelWriter == nil {
		return definitions
	}
	bindings := gcpiam.DomainDefinition()
	bindings.Handler = gcpiam.Handler{
		FactLoader:  handlers.FactLoader,
		Writer:      handlers.GCPIAMBindingReadModelWriter,
		Instruments: handlers.Instruments,
	}
	return append(definitions, bindings)
}
