// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/asset"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/materialization"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/inheritance"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/owners"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/shell"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/sql/relationship"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/runtime/declaration"
)

// implementedDefaultDomainDefinitions binds the reducer-owned handlers to the
// default domain catalog. It attaches the graph-projection and materialization
// handlers that are always present, then delegates to
// appendAdditiveDomainDefinitions for the source-neutral domains that are only
// wired when their explicit handler dependencies are provided. It lives in its
// own file to keep defaults.go under the package size budget.
func implementedDefaultDomainDefinitions(handlers DefaultHandlers) []DomainDefinition {
	definitions := make([]DomainDefinition, 0, len(DefaultDomainDefinitions())+1)
	for _, def := range DefaultDomainDefinitions() {
		switch def.Domain {
		case reducercontract.DomainWorkloadIdentity:
			def.Handler = workload.WorkloadIdentityHandler{
				Writer:         handlers.WorkloadIdentityWriter,
				PhasePublisher: handlers.GraphProjectionPhasePublisher,
			}
		case reducercontract.DomainCloudAssetResolution:
			def.Handler = asset.CloudAssetResolutionHandler{
				Writer:         handlers.CloudAssetResolutionWriter,
				PhasePublisher: handlers.GraphProjectionPhasePublisher,
			}
		case reducercontract.DomainDeploymentMapping:
			var crossRepoResolver *repo.CrossRepoRelationshipHandler
			if handlers.EvidenceFactLoader != nil && handlers.RepoDependencyIntentWriter != nil {
				crossRepoResolver = &repo.CrossRepoRelationshipHandler{
					EvidenceLoader:               handlers.EvidenceFactLoader,
					Assertions:                   handlers.AssertionLoader,
					Persister:                    handlers.ResolutionPersister,
					CorrelationWake:              handlers.DeployableUnitCorrelationWaker,
					IntentWriter:                 handlers.RepoDependencyIntentWriter,
					ScopeRepos:                   handlers.ScopeRepos,
					ReadinessLookup:              handlers.ReadinessLookup,
					ReadinessPrefetch:            handlers.ReadinessPrefetch,
					BackwardEvidenceInapplicable: handlers.BackwardEvidenceInapplicable,
					BackwardEvidenceMaxWait:      handlers.BackwardEvidenceMaxWait,
					Tracer:                       handlers.Tracer,
					Instruments:                  handlers.Instruments,
				}
			}
			platformHandler := family.PlatformMaterializationHandler{
				Writer:                          handlers.PlatformMaterializationWriter,
				WorkloadMaterializationReplayer: handlers.WorkloadMaterializationReplayer,
				PhasePublisher:                  handlers.GraphProjectionPhasePublisher,
			}
			// CrossRepoResolver is an interface (#6061), so assigning a nil
			// *crossrepo.CrossRepoRelationshipHandler into it would produce a non-nil
			// interface holding a nil pointer, and the handler's
			// "CrossRepoResolver != nil" guard would dereference it. Assign only
			// when the cross-repo dependencies were actually wired.
			if crossRepoResolver != nil {
				platformHandler.CrossRepoResolver = crossRepoResolver
			}
			def.Handler = platformHandler
		case reducercontract.DomainWorkloadMaterialization:
			def.Handler = reducercorr.WorkloadMaterializationHandler{
				FactLoader:                   handlers.FactLoader,
				ResolvedLoader:               handlers.ResolvedRelationshipLoader,
				ReopenFingerprintRecorder:    handlers.WorkloadMaterializationReopenFingerprintRecorder,
				InputLoader:                  handlers.WorkloadProjectionInputLoader,
				InfrastructurePlatformLookup: handlers.InfrastructurePlatformLookup,
				Materializer:                 handlers.WorkloadMaterializer,
				DependencyLookup:             handlers.WorkloadDependencyLookup,
				WorkloadDependencyEdgeWriter: handlers.WorkloadDependencyEdgeWriter,
				InstanceRetractionLookup:     handlers.InstanceRetractionLookup,
				RepositoryEdgeReader:         handlers.RepositoryEdgeReader,
				PhasePublisher:               handlers.GraphProjectionPhasePublisher,
				RepairQueue:                  handlers.GraphProjectionRepairQueue,
				// The handles_route (repo_id, path) presence writer (#2809) is wired
				// independently of the secrets/IAM uid presence writer, so workload
				// materialization records endpoint presence whenever the handles_route
				// gate is enabled — never coupled to the secrets/IAM flag.
				EndpointPresenceWriter: handlers.APIEndpointRepoPathPresenceWriter,
				AffectedGraph:          handlers.RefreshAffectedGraph,
				Tracer:                 handlers.Tracer,
				Instruments:            handlers.Instruments,
			}
		case reducercontract.DomainCodeCallMaterialization:
			def.Handler = materialization.Handler{
				FactLoader:   handlers.FactLoader,
				IntentWriter: handlers.CodeCallIntentWriter,
				Instruments:  handlers.Instruments,
			}
		case reducercontract.DomainPlatformInfraMaterialization:
			def.Handler = reducercloud.PlatformInfraMaterializationHandler{
				FactLoader:                 handlers.FactLoader,
				InfrastructureMaterializer: handlers.InfrastructurePlatformMaterializer,
				PlatformGraphLocker:        handlers.PlatformGraphLocker,
			}
		case reducercontract.DomainSemanticEntityMaterialization:
			semanticHandler := semantic.Handler{
				FactLoader:           handlers.FactLoader,
				Writer:               handlers.SemanticEntityWriter,
				PriorGenerationCheck: handlers.PriorGenerationCheck,
				GenerationCheck:      handlers.GenerationCheck,
				PhasePublisher:       handlers.GraphProjectionPhasePublisher,
			}
			// RepairQueue is an interface (#6061), so assigning a
			// semanticEntityRepairQueueAdapter wrapping a nil
			// handlers.GraphProjectionRepairQueue would produce a non-nil
			// interface holding a nil queue, and the handler's
			// "h.RepairQueue != nil" guard would dereference it on publish
			// failure. Assign only when the root repair queue was wired.
			if handlers.GraphProjectionRepairQueue != nil {
				semanticHandler.RepairQueue = semanticEntityRepairQueueAdapter{queue: handlers.GraphProjectionRepairQueue}
			}
			def.Handler = semanticHandler
		case reducercontract.DomainSQLRelationshipMaterialization:
			def.Handler = relationship.SQLRelationshipMaterializationHandler{
				FactLoader:   handlers.FactLoader,
				IntentWriter: handlers.SQLRelationshipIntentWriter,
			}
		case reducercontract.DomainShellExecMaterialization:
			def.Handler = shell.Handler{
				FactLoader:   handlers.FactLoader,
				IntentWriter: handlers.ShellExecIntentWriter,
			}
		case reducercontract.DomainInheritanceMaterialization:
			def.Handler = inheritance.MaterializationHandler{
				FactLoader:   handlers.FactLoader,
				IntentWriter: handlers.InheritanceIntentWriter,
			}
		case reducercontract.DomainDocumentationMaterialization:
			def.Handler = dependency.DocumentationEdgeMaterializationHandler{
				FactLoader:           handlers.FactLoader,
				EdgeWriter:           handlers.DocumentationEdgeWriter,
				PriorGenerationCheck: handlers.PriorGenerationCheck,
				Instruments:          handlers.Instruments,
				ScopeRepos:           handlers.ScopeRepos,
				WorkloadLookup:       handlers.WorkloadSiblingLookup,
				DocumentGraph:        handlers.DocumentGraphProjector,
			}
		case reducercontract.DomainRationaleMaterialization:
			def.Handler = dependency.RationaleEdgeMaterializationHandler{
				FactLoader:   handlers.FactLoader,
				IntentWriter: handlers.RationaleEdgeIntentWriter,
			}
		case reducercontract.DomainCodeownersOwnership:
			def.Handler = owners.Handler{
				FactLoader:           handlers.FactLoader,
				EdgeWriter:           handlers.CodeownersOwnershipEdgeWriter,
				PriorGenerationCheck: handlers.PriorGenerationCheck,
				Instruments:          handlers.Instruments,
			}
		case reducercontract.DomainSubmodulePin:
			def.Handler = dependency.SubmodulePinEdgeMaterializationHandler{
				FactLoader:           handlers.FactLoader,
				EdgeWriter:           handlers.SubmodulePinEdgeWriter,
				PriorGenerationCheck: handlers.PriorGenerationCheck,
				Instruments:          handlers.Instruments,
			}
		case reducercontract.DomainRuntimeDeclarationProjection:
			def.Handler = declaration.Handler{
				FactLoader:           handlers.FactLoader,
				Writer:               handlers.RuntimeDeclarationWriter,
				PriorGenerationCheck: handlers.PriorGenerationCheck,
				Instruments:          handlers.Instruments,
			}
		case reducercontract.DomainAdvisoryGroupProjection:
			def.Handler = advisorygroup.Handler{
				Winners:      handlers.AdvisoryGroupWinnersReader,
				Writer:       handlers.AdvisoryGroupWriter,
				ImpactWriter: handlers.AdvisoryGroupImpactWriter,
				Instruments:  handlers.Instruments,
			}
		}
		definitions = append(definitions, def)
	}
	return appendAdditiveDomainDefinitions(definitions, handlers)
}
