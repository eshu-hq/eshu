// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	registry "github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// CloudInventoryHandlers aliases [registry.CloudInventoryHandlers].
type (
	CloudInventoryHandlers = registry.CloudInventoryHandlers
	// CodeEvidenceHandlers aliases [registry.CodeEvidenceHandlers].
	CodeEvidenceHandlers = registry.CodeEvidenceHandlers
	// CrossScopeHandlers aliases [registry.CrossScopeHandlers].
	CrossScopeHandlers = registry.CrossScopeHandlers
	// CrossplaneHandlers aliases [registry.CrossplaneHandlers].
	CrossplaneHandlers = registry.CrossplaneHandlers
)

// DefaultDomainDefinitions aliases [registry.DefaultDomainDefinitions].
var DefaultDomainDefinitions = registry.DefaultDomainDefinitions

// DefaultHandlers aliases [registry.DefaultHandlers].
type (
	DefaultHandlers = registry.DefaultHandlers
	// DomainDefinition aliases [registry.DomainDefinition].
	DomainDefinition = registry.DomainDefinition
	// DriftHandlers aliases [registry.DriftHandlers].
	DriftHandlers = registry.DriftHandlers
	// GraphServiceRuntimeInstanceLoader aliases [registry.GraphServiceRuntimeInstanceLoader].
	GraphServiceRuntimeInstanceLoader = registry.GraphServiceRuntimeInstanceLoader
	// Handler aliases [registry.Handler].
	Handler = registry.Handler
	// HandlerFunc aliases [registry.HandlerFunc].
	HandlerFunc = registry.HandlerFunc
	// IncidentRoutingHandlers aliases [registry.IncidentRoutingHandlers].
	IncidentRoutingHandlers = registry.IncidentRoutingHandlers
	// KubernetesHandlers aliases [registry.KubernetesHandlers].
	KubernetesHandlers = registry.KubernetesHandlers
)

// NewDefaultRegistry aliases [registry.NewDefaultRegistry].
var (
	NewDefaultRegistry = registry.NewDefaultRegistry
	// NewRegistry aliases [registry.NewRegistry].
	NewRegistry = registry.NewRegistry
)

// OwnershipShape aliases [registry.OwnershipShape].
type (
	OwnershipShape = registry.OwnershipShape
	// Registry aliases [registry.Registry].
	Registry = registry.Registry
	// SearchDocumentHandlers aliases [registry.SearchDocumentHandlers].
	SearchDocumentHandlers = registry.SearchDocumentHandlers
	// SupplyChainSecurityHandlers aliases [registry.SupplyChainSecurityHandlers].
	SupplyChainSecurityHandlers = registry.SupplyChainSecurityHandlers
	// ProjectedSourceLedger aliases [reducercontract.ProjectedSourceLedger].
	ProjectedSourceLedger = reducercontract.ProjectedSourceLedger
	// GraphQueryRunner aliases [reducercontract.GraphQueryRunner].
	GraphQueryRunner = reducercontract.GraphQueryRunner
	// ProjectionContext aliases [sharedintent.ProjectionContext].
	ProjectionContext = sharedintent.ProjectionContext
)
