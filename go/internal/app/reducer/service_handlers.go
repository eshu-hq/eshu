// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/trace"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/asset"
	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage/assets"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	pgcloudownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	pgcloudposture "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/reader"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type defaultHandlersInput struct {
	database                         db.ExecQueryer
	cypherExec                       contractwrite.Executor
	graphReader                      readport.GraphQuery
	edgeWriterForHandlers            *edgewriter.EdgeWriter
	graphWriters                     appgraph.CanonicalWriters
	secretsIAMGraphWriter            access.SecretsIAMGraphWriter
	presence                         appgraph.EndpointPresenceWirings
	relationshipStore                *pgrel.RelationshipStore
	factStore                        *factstore.FactStore
	graphProjectionStateStore        *phase.GraphProjectionPhaseStateStore
	graphProjectionRepairQueue       *recovery.GraphProjectionPhaseRepairQueueStore
	graphProjectionReadinessLookup   readiness.ReadinessLookup
	graphProjectionReadinessPrefetch readiness.ReadinessPrefetch
	projectedSourceEdgeStore         valueflow.ProjectedSourceEdgeStore
	semanticEntityWriter             *entity.SemanticEntityWriter
	workQueue                        reducerqueue.ReducerQueue
	delegatedAdminAccounts           map[string]struct{}
	rulePacks                        []rulepack.CompiledPack
	getenv                           func(string) string
	tracer                           trace.Tracer
	instruments                      *telemetry.Instruments
	logger                           *slog.Logger
}

func buildDefaultHandlers(in defaultHandlersInput) registry.DefaultHandlers {
	h := buildCoreDefaultHandlers(in)
	attachCloudAndServiceHandlers(&h, in)
	attachRulePackHandlers(&h, in)
	return h
}

func buildCoreDefaultHandlers(in defaultHandlersInput) registry.DefaultHandlers {
	relationshipGenerationActive := pgrel.NewRelationshipGenerationActiveLookup(in.relationshipStore)
	resolutionsComplete := pgrel.NewRelationshipGenerationsCompleteLookup(in.relationshipStore)
	incompleteScopes := pgrel.NewRelationshipGenerationsIncompleteScopesLookup(in.relationshipStore)
	resolutionProducer := liveness.NewResolutionProducerLookup(in.database)
	admissionDecisionWriter := handlers.NewAdmissionDecisionWriter(in.database)
	codeCallIntentWriter := valueflow.NewCodeCallIntentWriterWithInstruments(in.database, in.instruments)
	repoDependencyIntentWriter := intentsstore.NewSharedIntentAcceptanceWriterWithInstruments(in.database, in.instruments)

	return registry.DefaultHandlers{
		DeployableUnitCorrelationHandler: reducercorr.DeployableUnitCorrelationHandler{
			FactLoader:                in.factStore,
			ResolvedLoader:            in.relationshipStore,
			PhasePublisher:            in.graphProjectionStateStore,
			EdgeWriter:                in.edgeWriterForHandlers,
			AdmissionDecisionWriter:   admissionDecisionWriter,
			ResolutionActiveLookup:    relationshipGenerationActive,
			ResolutionsCompleteLookup: resolutionsComplete,
			IncompleteScopesLookup:    incompleteScopes,
			ResolutionProducerLookup:  resolutionProducer,
			CanonicalQuiescence:       observer.NewReducerGraphDrain(in.database),
			ReopenFingerprintRecorder: in.relationshipStore,
			EdgeVerifier:              in.edgeWriterForHandlers,
			Logger:                    in.logger,
		},
		WorkloadProjectionInputLoader: reducercorr.CorrelatedWorkloadProjectionInputLoader{
			FactLoader:                in.factStore,
			ResolvedLoader:            in.relationshipStore,
			ScopeResolver:             freshness.RepoScopeResolver{DB: in.database},
			ResolutionActiveLookup:    relationshipGenerationActive,
			ResolutionsCompleteLookup: resolutionsComplete,
			IncompleteScopesLookup:    incompleteScopes,
			ResolutionProducerLookup:  resolutionProducer,
			Instruments:               in.instruments,
			Logger:                    in.logger,
		},
		WorkloadDependencyLookup:                           appgraph.Neo4jWorkloadDependencyLookup{Reader: in.graphReader},
		InstanceRetractionLookup:                           appgraph.Neo4jWorkloadInstanceRetractionLookup{Reader: in.graphReader},
		RepositoryEdgeReader:                               in.graphReader,
		WorkloadIdentityWriter:                             workload.PostgresWorkloadIdentityWriter{DB: in.database},
		CloudAssetResolutionWriter:                         asset.PostgresCloudAssetResolutionWriter{DB: in.database},
		PlatformMaterializationWriter:                      family.PostgresPlatformMaterializationWriter{DB: in.database},
		PlatformGraphLocker:                                handlers.PlatformGraphLockerForReducer(in.database),
		WorkloadMaterializationReplayer:                    in.workQueue,
		WorkloadMaterializer:                               appgraph.NewProbedWorkloadMaterializer(in.cypherExec, in.logger, in.instruments, appgraph.Neo4jWorkloadSiblingLookup{Reader: in.graphReader}),
		WorkloadSiblingLookup:                              appgraph.Neo4jWorkloadSiblingLookup{Reader: in.graphReader},
		InfrastructurePlatformMaterializer:                 cloud.NewInfrastructurePlatformMaterializer(in.cypherExec),
		InfrastructurePlatformLookup:                       cloud.GraphInfrastructurePlatformLookup{Graph: in.graphReader},
		RefreshAffectedGraph:                               in.graphReader,
		FactLoader:                                         in.factStore,
		CrossScopeHandlers:                                 handlers.BuildCrossScopeHandlers(in.database, in.graphReader, in.cypherExec, in.logger),
		AdmissionDecisionWriter:                            admissionDecisionWriter,
		CodeCallIntentWriter:                               codeCallIntentWriter,
		GraphProjectionPhasePublisher:                      in.graphProjectionStateStore,
		GraphProjectionRepairQueue:                         in.graphProjectionRepairQueue,
		ReadinessLookup:                                    in.graphProjectionReadinessLookup,
		ReadinessPrefetch:                                  in.graphProjectionReadinessPrefetch,
		BackwardEvidenceInapplicable:                       maintenance.BackwardEvidenceInapplicableLookup(in.database),
		BackwardEvidenceMaxWait:                            maintenance.LoadCrossRepoBackwardEvidenceMaxWait(in.getenv),
		SemanticEntityWriter:                               in.semanticEntityWriter,
		SQLRelationshipEdgeWriter:                          in.edgeWriterForHandlers,
		InheritanceIntentWriter:                            repoDependencyIntentWriter,
		SQLRelationshipIntentWriter:                        repoDependencyIntentWriter,
		ShellExecIntentWriter:                              repoDependencyIntentWriter,
		RationaleEdgeIntentWriter:                          repoDependencyIntentWriter,
		DocumentationEdgeWriter:                            in.edgeWriterForHandlers,
		CodeownersOwnershipEdgeWriter:                      in.edgeWriterForHandlers,
		RationaleEdgeWriter:                                in.edgeWriterForHandlers,
		EvidenceFactLoader:                                 in.relationshipStore,
		AssertionLoader:                                    in.relationshipStore,
		ResolutionPersister:                                in.relationshipStore,
		DeployableUnitCorrelationWaker:                     in.relationshipStore,
		ScopeRepos:                                         in.relationshipStore,
		ResolvedRelationshipLoader:                         in.relationshipStore,
		WorkloadMaterializationReopenFingerprintRecorder:   in.relationshipStore,
		ServiceCatalogCorrelationReopenFingerprintRecorder: in.relationshipStore,
		RepoDependencyIntentWriter:                         repoDependencyIntentWriter,
		RepoDependencyEdgeWriter:                           in.edgeWriterForHandlers,
		WorkloadDependencyEdgeWriter:                       in.edgeWriterForHandlers,
		SubmodulePinEdgeWriter:                             in.edgeWriterForHandlers,
		GenerationCheck:                                    pgingestion.NewGenerationFreshnessCheck(in.database),
		ActiveGeneration:                                   pgingestion.NewActiveGenerationID(in.database),
		PriorGenerationCheck:                               pgingestion.NewPriorGenerationCheck(in.database),
		PriorGeneration:                                    pgingestion.NewPriorGenerationID(in.database),
		Tracer:                                             in.tracer,
		Instruments:                                        in.instruments,
	}
}

func attachCloudAndServiceHandlers(h *registry.DefaultHandlers, in defaultHandlersInput) {
	cloudInventoryHandlers, tfstateCloudARNLookup := handlers.BuildCloudInventoryHandlers(in.database, in.instruments, in.logger)
	gw := in.graphWriters
	h.CloudResourceNodeWriter = gw.CloudResourceNode
	h.EC2InstanceNodeWriter = gw.EC2InstanceNode
	h.CloudResourceNodeRetracter = gw.CloudResourceRetracter
	h.EC2InstanceNodeRetracter = gw.EC2InstanceRetracter
	h.CloudResourceEdgeWriter = gw.CloudResourceEdge
	h.CloudResourceContainerImageEdgeWriter = gw.CloudResourceContainerImageEdge
	h.CloudResourceOwnershipEdgeWriter = gw.CloudResourceOwnership
	h.CloudResourceOwnershipWorkflowLookup = pgcloudownership.NewWorkflowImageStore(in.database, 0)
	h.CloudResourceOwnershipDeployTargetLookup = pgcloudownership.NewWorkflowImageStore(in.database, 0)
	h.CloudResourceOwnershipEvidenceReader = cloudownership.Neo4jEvidenceReader{Graph: in.graphReader}
	h.AppliedAsEdgeWriter = gw.AppliedAsEdge
	h.TerraformStateCloudARNLookup = tfstateCloudARNLookup
	h.TerraformStateNodeExistence = tfstatecloud.GraphStateNodeExistenceLookup{Graph: in.graphReader}
	h.TerraformStateCrossStackLookup = handlers.TerraformStateCrossStackLookupFor(in.database, in.instruments, in.logger)
	h.TerraformStateCrossStackEdgeWriter = gw.AppliedCrossStackEdge
	h.DNSRecordStore = clouddns.NewStore(in.database)
	h.DNSRecordGraphWriter = gw.DNSRecord
	h.CloudflareOriginLookup = pgcloudflare.NewOriginCandidateStore(in.database)
	h.CloudflareGraphWriter = gw.Cloudflare
	h.CloudSecurityFindingResourceLookup = appgraph.SecurityFindingResourceLookup(in.graphReader)
	h.CloudSecurityFindingGraphWriter = gw.CloudSecurityFinding
	h.CloudSecurityFindingDelegatedAdminAccounts = in.delegatedAdminAccounts
	h.CloudPostureStore = pgcloudposture.NewPostureStore(in.database)
	h.CloudPostureSnapshotStore = pgcloudposture.NewSnapshotStore(in.database)
	h.CloudPostureFindingStore = pgcloudposture.NewFindingStore(in.database)
	h.CloudPostureTrustedAdvisorChecksStore = pgcloudposture.NewTrustedAdvisorStore(in.database)
	h.CloudPostureTrustedAdvisorResourcesStore = pgcloudposture.NewTrustedAdvisorStore(in.database)
	h.CloudPostureAccountMetadataStore = pgcloudposture.NewAccountMetadataStore(in.database)
	h.CloudPostureExposureProjector = appgraph.CloudPostureExposureProjector(in.graphReader, in.database)
	h.ContainerImageExistence = identity.GraphContainerImageExistenceLookup{Graph: in.graphReader}
	h.GCPCloudResourceEdgeWriter = gw.GCPCloudResourceEdge
	h.AzureCloudResourceEdgeWriter = gw.AzureCloudResourceEdge
	h.WorkloadCloudRelationshipEdgeWriter = gw.WorkloadCloudRelationshipEdge
	h.ECSBindingDeclarationCensus = serviceevidence.NewECSBindingDeclarationCensusStore(in.database, 0)
	h.ECSBindingTfstateLookup = handlers.ECSBindingTfstateLookupFor(in.database)
	h.ECSBindingInstanceEnvironments = appgraph.Neo4jECSBindingInstanceLookup{Reader: in.graphReader}
	h.SecurityGroupEndpointNodeWriter = gw.SecurityGroupEndpointNode
	h.SecurityGroupRuleNodeWriter = gw.SecurityGroupReachability
	h.SecurityGroupReachabilityWriter = gw.SecurityGroupReachability
	h.VPCLateralReachabilityWriter = gw.VPCLateralReachability
	h.IAMEscalationEdgeWriter = gw.IAMEscalationEdge
	h.IAMCanPerformEdgeWriter = gw.IAMCanPerformEdge
	h.IAMBroadGrantWriter = gw.IAMBroadGrant
	h.ObservabilityCoverageEdgeWriter = gw.ObservabilityCoverageEdge
	h.ProjectedSourceLedger = in.projectedSourceEdgeStore
	h.IAMCanAssumeEdgeWriter = gw.IAMCanAssumeEdge
	h.S3LogsToEdgeWriter = gw.S3LogsToEdge
	h.UnifiedLogsToWriter = gw.UnifiedLogsTo
	h.S3ExternalPrincipalGrantWriter = gw.S3ExternalPrincipalGrant
	h.RDSPostureNodeWriter = gw.RDSPostureNode
	h.EC2InstanceIdentityNodeWriter = gw.EC2InstanceIdentityNode
	h.EC2UsesProfileEdgeWriter = gw.EC2UsesProfileEdge
	h.IAMInstanceProfileRoleEdgeWriter = gw.IAMInstanceProfileRoleEdge
	h.EC2InternetExposureNodeWriter = gw.EC2InternetExposureNode
	h.IndirectExposureWriter = gw.IndirectExposure
	h.ToxicCombinationWriter = appgraph.ToxicCombinationReducerAdapter{Writer: gw.ToxicCombination}
	h.EC2BlockDeviceKMSPostureNodeWriter = gw.EC2BlockDeviceKMSPostureNode
	h.S3InternetExposureNodeWriter = gw.S3InternetExposureNode
	h.SSMHostGraphWriter = handlers.SSMHostGraphWriterAdapter{Writer: gw.SSMHostInventory}
	h.SSMHostBounds = handlers.LoadSSMHostBounds(in.getenv)
	h.ContainerImageIdentityWriter = handlers.ContainerImageIdentityWriterFor(in.database)
	h.ContainerImageIdentityGenerationCheck = pgingestion.NewGenerationFreshnessCheck(in.database)
	h.ContainerImageIdentityEpochLoader = in.factStore
	h.ContainerImageIdentityReopenRecorder = pgingestion.NewIngestionStore(in.database)
	h.PackageProvenanceEdgeWriter = gw.ProvenanceEdge
	h.ContainerImageProvenanceEdgeWriter = gw.ProvenanceEdge
	h.ContainerImageDerivedFromEdgeWriter = gw.ProvenanceEdge
	h.CICDRunCorrelationWriter = handlers.NewCICDRunCorrelationWriter(in.database)
	h.SupplyChainReadModelProjector = handlers.NewSupplyChainReadModelProjector(in.database, in.instruments)
	h.WorkItemReadModelWriter = handlers.NewWorkItemReadModelWriter(in.database)
	h.GCPIAMBindingReadModelWriter = handlers.NewGCPIAMBindingReadModelWriter(in.database)
	h.VaultInventoryProjector = handlers.NewVaultInventoryProjector(in.database, in.factStore, in.instruments)
	h.SupplyChainGraphProjector = handlers.NewSupplyChainGraphProjector(gw, in.instruments)
	h.WorkItemGraphProjector = handlers.NewWorkItemGraphProjector(in.database, gw, in.instruments)
	h.IncidentFindingProjector = handlers.NewIncidentFindingProjector(in.database, gw, in.graphReader, in.instruments)
	h.DocumentGraphProjector = handlers.NewDocumentGraphProjector(gw, in.instruments)
	h.AdvisoryGroupImpactWriter = gw.SupplyChain
	h.ServiceCatalogCorrelationWriter = service.PostgresServiceCatalogCorrelationWriter{DB: in.database}
	h.ServiceMaterializationWriter = handlers.ServiceMaterializationWriterFor(in.database)
	h.ServiceDocumentationEvidenceLoader = handlers.ServiceDocumentationEvidenceLoaderFor(in.database)
	h.ServiceIncidentEvidenceLoader = handlers.ServiceIncidentEvidenceLoaderFor(in.database)
	h.ServiceRuntimeInstanceLoader = registry.GraphServiceRuntimeInstanceLoader{Graph: in.graphReader}
	h.ServiceRuntimeProducerReadiness = producerreadiness.Store{DB: in.database}
	h.ServiceVulnerabilityAdvisoryLoader = serviceevidence.NewServiceVulnerabilityAdvisoryLoader(in.database, in.instruments)
	h.ObservabilityCoverageCorrelationWriter = coverage.PostgresObservabilityCoverageCorrelationWriter{DB: in.database}
	h.ObservabilityAssetsProjector = obsassets.NewProjector(pgobs.NewStore(in.database), in.instruments)
	h.ObservabilityTopologyWriter = gw.ObservabilityCoverageEdge
	h.PackageWriter = correlation.PostgresPackageWriter{DB: in.database}
	h.DriftHandlers = handlers.BuildDriftHandlers(in.database, in.tracer, in.instruments, in.logger, in.getenv)
	h.SearchDocumentHandlers = handlers.BuildSearchDocumentHandlers(in.database, in.instruments, in.tracer, in.logger)
	h.CloudInventoryHandlers = cloudInventoryHandlers
	h.KubernetesHandlers = handlers.BuildKubernetesHandlers(in.database, in.factStore, gw, in.graphReader, in.instruments)
	h.CrossplaneHandlers = handlers.BuildCrossplaneHandlers(in.database, gw, in.graphReader)
	h.SupplyChainSecurityHandlers = maintenance.WithSupplyChainImpactStage2BFlags(
		handlers.BuildSupplyChainSecurityHandlers(in.database, *in.factStore, in.secretsIAMGraphWriter, in.presence, in.instruments),
		in.getenv,
	)
	h.IncidentRoutingHandlers = handlers.BuildIncidentRoutingHandlers(in.database, *in.factStore, gw, in.instruments)
	h.CodeEvidenceHandlers = handlers.BuildCodeEvidenceHandlers(in.database, *in.factStore, gw, in.graphReader, in.logger)
}

// attachRulePackHandlers wires the compiled rule packs to the snapshot fact
// reader and the generic Neo4j writers. The registry registers each pack
// through one loop; nothing here is per domain.
func attachRulePackHandlers(h *registry.DefaultHandlers, in defaultHandlersInput) {
	if len(in.rulePacks) == 0 {
		return
	}
	h.RulePacks = in.rulePacks
	h.RulePackFactReader = snapshotReader{reader.New(reader.Env{DB: in.database, Instruments: in.instruments, Logger: in.logger})}
	h.RulePackNodeWriter = in.graphWriters.GenericNode
	h.RulePackEdgeWriter = in.graphWriters.GenericEdge
	h.RulePackPropertyWriter = in.graphWriters.GenericNodeProperty
}

// snapshotReader adapts *reader.Reader to rulepack.SnapshotReader. The bound
// reader.FactReader already has the rulepack.FactReader method set, and reader
// errors pass through unchanged so *reader.RowLimitExceededError and
// *reader.DeltaBaseRefusedError keep their types.
type snapshotReader struct{ r *reader.Reader }

func (s snapshotReader) WithSnapshot(ctx context.Context, read func(rulepack.FactReader) error) error {
	return s.r.WithSnapshot(ctx, func(fr reader.FactReader) error { return read(fr) })
}
