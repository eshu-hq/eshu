// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main //nolint:filelength // 618 lines: reducer service assembly; the #8211 handler-timeout wiring tipped it over the cap.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/cleanup"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/config/artifacts"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/poison"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/scoperetire"
	"github.com/eshu-hq/eshu/go/internal/reducer/searchvector"

	"github.com/eshu-hq/eshu/go/internal/reducer/servicecatalog"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	cloudownership "github.com/eshu-hq/eshu/go/internal/reducer/cloud/ownership"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudasset"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/platformfam"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	pgcloudownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	pgcloudposture "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	postgreswake "github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func buildReducerService(
	ctx context.Context,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	cypherExec reducer.CypherExecutor,
	intentStore *postgres.SharedIntentStore,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	identityCache *postgres.IdentityEpochCache,
) (reducer.Service, error) {
	return buildReducerServiceWithLSNReader(
		ctx, database, neo4jExec, cypherExec, intentStore,
		neo4jReader, graphReader, getenv, tracer, instruments, logger, identityCache, nil, nil,
	)
}

func buildReducerServiceWithLSNReader(
	ctx context.Context,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	cypherExec reducer.CypherExecutor,
	intentStore *postgres.SharedIntentStore,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	identityCache *postgres.IdentityEpochCache,
	lsnReader db.LSNFencedReader,
	gate *maintgate.Gate,
) (reducer.Service, error) {
	graphBackend, searchKey, err := loadReducerGraphBackend(getenv)
	if err != nil {
		return reducer.Service{}, err
	}
	claimDomains, err := loadReducerClaimDomains(getenv)
	if err != nil {
		return reducer.Service{}, fmt.Errorf("load reducer claim domains: %w", err)
	}
	delegatedAdminAccounts, err := loadDelegatedAdminAccounts(getenv)
	if err != nil {
		return reducer.Service{}, err
	}
	maintenanceEnabled, err := loadReducerMaintenanceEnabled(getenv)
	if err != nil {
		return reducer.Service{}, err
	}
	workers := loadReducerWorkerCount(getenv, graphBackend)
	if err := validateReducerMaintenanceConfig(getenv, maintenanceEnabled, claimDomains, workers); err != nil {
		return reducer.Service{}, err
	}
	sharedCfg := worker.LoadConfig(getenv)
	sharedCfg.LeaseOwner = loadSharedProjectionLeaseOwner(getenv)
	codeCallCfg := loadCodeCallProjectionConfig(getenv)
	repoDependencyCfg := loadRepoDependencyProjectionConfig(getenv, graphBackend)
	repairCfg := loadGraphProjectionPhaseRepairConfig(getenv)
	var (
		generationRetentionCfg       generationRetentionConfig
		generationLivenessCfg        generationLivenessConfig
		poisonLivenessCfg            poisonLivenessConfig
		graphOrphanSweepCfg          graphOrphanSweepConfig
		codeValueFlowStaleCleanupCfg codeValueFlowStaleCleanupConfig
		searchVectorBuildRunner      *searchvector.SearchVectorBuildRunner
	)
	if maintenanceEnabled {
		generationRetentionCfg = loadGenerationRetentionConfig(getenv)
		if err := validateGenerationRetentionConfig(getenv, generationRetentionCfg); err != nil {
			return reducer.Service{}, err
		}
		logGenerationRetentionHardCeilingLift(ctx, logger, generationRetentionCfg)
		generationLivenessCfg = loadGenerationLivenessConfig(getenv)
		warnGenerationLivenessProgressWindowClamp(ctx, logger, generationLivenessCfg)
		poisonLivenessCfg = loadPoisonLivenessConfig(getenv)
		graphOrphanSweepCfg = loadGraphOrphanSweepConfig(getenv)
		codeValueFlowStaleCleanupCfg = loadCodeValueFlowStaleCleanupConfig(getenv)
		searchVectorBuildRunner, err = searchVectorBuildRunnerFor(database, getenv, logger, instruments)
		if err != nil {
			return reducer.Service{}, err
		}
		if gate != nil && searchVectorBuildRunner != nil {
			searchVectorBuildRunner.Gate = gate
		}
		if err := seedSearchVectorScopeState(ctx, searchVectorBuildRunner, database, logger); err != nil {
			return reducer.Service{}, err
		}
	} else if logger != nil {
		logger.Warn(
			"reducer general maintenance side runners disabled; generation retention, liveness sweep, poison recovery, and status-summary maintenance are off on this lane; at least one reducer lane in production must keep ESHU_REDUCER_MAINTENANCE_ENABLED=true",
			"domains", reducerDomainStrings(claimDomains),
		)
	}
	codeCallEdgeBatchSize, codeCallEdgeGroupBatchSize := loadCodeCallEdgeWriterTuning(getenv)
	inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize := loadSharedEdgeWriterGroupTuning(getenv)
	repoDependencyRetractStatementTiming := loadRepoDependencyRetractStatementTiming(getenv)
	serviceMaterializationWriter := serviceMaterializationWriterFor(database)
	serviceDocumentationEvidenceLoader := serviceDocumentationEvidenceLoaderFor(database)
	serviceIncidentEvidenceLoader := serviceIncidentEvidenceLoaderFor(database)
	nornicDBGroupedWrites, err := resolveNornicDBGroupedWrites(getenv, graphBackend, logger)
	if err != nil {
		return reducer.Service{}, err
	}

	graphChain, err := buildReducerGraphWriteChain(neo4jExec, cypherExec, getenv, instruments, logger)
	if err != nil {
		return reducer.Service{}, err
	}
	graphWriteGate := graphChain.gate
	rawNeo4jExec := graphChain.raw
	neo4jExec = graphChain.canonical
	cypherExec = graphChain.cypher
	leaseExpiryBarrier := graphChain.barrier

	edgeWriterForHandlers := newHandlerEdgeWriter(neo4jExec, neo4jBatchSize(getenv), instruments, logger, inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize)
	edgeWriterForHandlers.SQLRelationshipSequentialWrites = graphBackend == runtimecfg.GraphBackendNornicDB
	graphWriters := newReducerCanonicalGraphWriters(neo4jExec, graphReader, neo4jBatchSize(getenv), database, instruments, searchKey)
	secretsIAMGraphWriter, err := secretsIAMGraphProjectionWriter(getenv, neo4jExec, neo4jBatchSize(getenv), logger)
	if err != nil {
		return reducer.Service{}, err
	}
	presence := newEndpointPresenceWirings(getenv, secretsIAMGraphWriter != nil, database)
	relationshipStore := postgres.NewRelationshipStore(database).WithInstruments(instruments)
	relationshipGenerationActive := postgres.NewRelationshipGenerationActiveLookup(relationshipStore)
	// Corpus-wide fence for derivation that merges foreign resolved reads
	// (workload materialization, deployable-unit correlation): those loaders
	// must not succeed while any active scope's current relationship
	// generation is inactive (#6184).
	resolutionsComplete := postgres.NewRelationshipGenerationsCompleteLookup(relationshipStore)
	// Best-effort holder list for fence deferral errors (#6730).
	incompleteScopes := postgres.NewRelationshipGenerationsIncompleteScopesLookup(relationshipStore)
	// #7597: a closed own gate reads its deployment_mapping producer.
	resolutionProducer := postgres.NewResolutionProducerLookup(database)
	factStore := newReducerFactStore(database, identityCache, instruments, logger)
	if lsnReader != nil {
		factStore = factStore.WithLSNFencedReader(lsnReader)
	}
	admissionDecisionWriter := newAdmissionDecisionWriter(database)
	codeCallIntentWriter := postgres.NewCodeCallIntentWriterWithInstruments(database, instruments)
	repoDependencyIntentWriter := postgres.NewSharedIntentAcceptanceWriterWithInstruments(database, instruments)
	acceptedGenerationPrefetch := postgres.NewAcceptedGenerationPrefetch(database)
	graphProjectionStateStore := postgres.NewGraphProjectionPhaseStateStore(database)
	clk := clock.System() // injected queue/lease/reap clock (#4121); == time.Now() in prod
	graphProjectionRepairQueue := configureGraphProjectionRepairQueue(database, clk)
	graphProjectionReadinessLookup := postgres.NewGraphProjectionReadinessLookup(database)
	graphProjectionReadinessPrefetch := postgres.NewGraphProjectionReadinessPrefetch(database)
	var (
		generationRetentionRunner       *retention.Runner
		generationLivenessRunner        *liveness.Runner
		runners                         activationRunners
		poisonLivenessRunner            *poison.Runner
		graphOrphanSweepRunner          *orphan.Runner
		scopeRetirementRunner           *scoperetire.Runner
		codeValueFlowStaleCleanupRunner *cleanup.Runner
	)
	if maintenanceEnabled {
		generationRetentionRunner = generationRetentionRunnerFor(database, intentStore, generationRetentionCfg, logger, tracer)
		if generationRetentionRunner != nil {
			generationRetentionRunner.Instruments = instruments
			generationRetentionRunner.Logger = logger
		}
		generationLivenessRunner = generationLivenessRunnerFor(database, generationLivenessCfg)
		if generationLivenessRunner != nil {
			generationLivenessRunner.Instruments = instruments
			generationLivenessRunner.Logger = logger
		}
		runners, err = activationRunnersFor(getenv, database, tracer, instruments, logger)
		if err != nil {
			return reducer.Service{}, err
		}
		poisonLivenessRunner = poisonLivenessRunnerFor(database, poisonLivenessCfg)
		if poisonLivenessRunner != nil {
			poisonLivenessRunner.Instruments = instruments
			poisonLivenessRunner.Logger = logger
		}
		graphOrphanSweepRunner = graphOrphanSweepRunnerFor(neo4jExec, graphReader, intentStore, graphOrphanSweepCfg, relationshipStore)
		if graphOrphanSweepRunner != nil {
			graphOrphanSweepRunner.Logger = logger
			if gate != nil {
				graphOrphanSweepRunner.Gate = gate
			}
		}
		scopeRetirementRunner = scopeRetirementRunnerFor(database, neo4jReader, gate, logger)
		codeValueFlowStaleCleanupRunner = codeValueFlowStaleCleanupRunnerFor(
			database,
			graphWriters.codeTaintEvidence,
			graphWriters.codeTaintEvidence,
			graphWriters.codeInterprocEvidence,
			graphWriters.codeInterprocEvidence,
			intentStore,
			codeValueFlowStaleCleanupCfg,
		)
		if codeValueFlowStaleCleanupRunner != nil {
			codeValueFlowStaleCleanupRunner.Logger = logger
			if gate != nil {
				codeValueFlowStaleCleanupRunner.Gate = gate
			}
		}
	}
	// Seed the projected-edge/node/source-edge ledgers from existing graph state
	// (one-time, idempotent backfills; see seedReducerProjectedSourceLedgers'
	// doc in canonical_graph_writers.go). Must run before stale-cleanup, fixpoint
	// projection, or any ledger-anchored RetractXxxByUIDs call in the
	// AWS/Azure/GCP/observability/security-group-reachability materialization
	// handlers wired below start retracting, so the first post-deploy retract is
	// not a no-op that orphans pre-ledger edges. projectedSourceEdgeStore is
	// reused as DefaultHandlers.ProjectedSourceLedger below so both the backfill
	// and the runtime handlers share one store.
	projectedSourceEdgeStore, err := seedReducerProjectedSourceLedgers(database, graphReader)
	if err != nil {
		return reducer.Service{}, err
	}

	// Semantic path: permit gate OUTSIDE the write timeout (#3652 P1); see
	// boundSemanticEntityExecutor.
	semanticEntityExecutor := graphWriteGate.boundSemanticEntityExecutor(
		rawNeo4jExec,
		graphBackend,
		reducerTransactionTimeout(graphBackend, getenv),
		nornicDBGroupedWrites,
	)
	semanticEntityWriter, err := semanticEntityWriterForGraphBackend(semanticEntityExecutor, neo4jBatchSize(getenv), graphBackend, getenv, postgres.NewGenerationFreshnessCheck(database))
	if err != nil {
		return reducer.Service{}, err
	}
	retryCfg, err := loadReducerQueueConfig(getenv)
	if err != nil {
		return reducer.Service{}, err
	}
	projectorDrainGate, err := loadReducerProjectorDrainGate(getenv, graphBackend)
	if err != nil {
		return reducer.Service{}, fmt.Errorf("load reducer projector drain gate: %w", err)
	}
	if projectorDrainGate && logger != nil {
		logger.Info(
			"reducer claims will wait for source-local projection drain",
			"graph_backend", string(graphBackend),
			"query_profile", string(runtimeprofile.ProfileLocalAuthoritative),
		)
	}
	handlerTimeout, err := loadReducerHandlerTimeout(getenv)
	if err != nil {
		return reducer.Service{}, fmt.Errorf("load reducer handler timeout: %w", err)
	}
	handlerTimeoutOverrides, err := loadReducerHandlerTimeoutOverrides(getenv)
	if err != nil {
		return reducer.Service{}, fmt.Errorf("load reducer handler timeout overrides: %w", err)
	}
	if logger != nil {
		if handlerTimeoutsEnforced(handlerTimeout, handlerTimeoutOverrides) {
			logger.Info(
				"reducer handler timeouts enforced",
				"default", handlerTimeout.String(),
				"overrides", len(handlerTimeoutOverrides),
			)
		} else {
			logger.Info("reducer handler timeouts disabled")
		}
	}
	if len(claimDomains) > 0 && logger != nil {
		logger.Info(
			"reducer claims restricted to domains",
			"domains", reducerDomainStrings(claimDomains),
		)
	}
	workQueue, err := configureReducerQueue(database, retryCfg, claimDomains, projectorDrainGate, getenv, graphBackend, clk, instruments, logger)
	if err != nil {
		return reducer.Service{}, err
	}

	cloudInventoryHandlers, tfstateCloudARNLookup := buildReducerCloudInventoryHandlers(database, instruments, logger)
	executor, err := reducer.NewDefaultRuntime(reducer.DefaultHandlers{
		DeployableUnitCorrelationHandler: reducer.DeployableUnitCorrelationHandler{
			FactLoader:                factStore,
			ResolvedLoader:            relationshipStore,
			PhasePublisher:            graphProjectionStateStore,
			EdgeWriter:                edgeWriterForHandlers,
			AdmissionDecisionWriter:   admissionDecisionWriter,
			ResolutionActiveLookup:    relationshipGenerationActive,
			ResolutionsCompleteLookup: resolutionsComplete,
			IncompleteScopesLookup:    incompleteScopes,
			ResolutionProducerLookup:  resolutionProducer,
			CanonicalQuiescence:       postgres.NewReducerGraphDrain(database),
			ReopenFingerprintRecorder: relationshipStore,
			EdgeVerifier:              edgeWriterForHandlers,
			Logger:                    logger,
		},
		WorkloadProjectionInputLoader: reducer.CorrelatedWorkloadProjectionInputLoader{
			FactLoader:                factStore,
			ResolvedLoader:            relationshipStore,
			ScopeResolver:             postgres.RepoScopeResolver{DB: database},
			ResolutionActiveLookup:    relationshipGenerationActive,
			ResolutionsCompleteLookup: resolutionsComplete,
			IncompleteScopesLookup:    incompleteScopes,
			ResolutionProducerLookup:  resolutionProducer,
			Instruments:               instruments,
			Logger:                    logger,
		},
		WorkloadDependencyLookup:        neo4jWorkloadDependencyLookup{reader: graphReader},
		InstanceRetractionLookup:        neo4jWorkloadInstanceRetractionLookup{reader: graphReader},
		RepositoryEdgeReader:            graphReader,
		WorkloadIdentityWriter:          reducer.PostgresWorkloadIdentityWriter{DB: database},
		CloudAssetResolutionWriter:      cloudasset.PostgresCloudAssetResolutionWriter{DB: database},
		PlatformMaterializationWriter:   platformfam.PostgresPlatformMaterializationWriter{DB: database},
		PlatformGraphLocker:             platformGraphLockerForReducer(database),
		WorkloadMaterializationReplayer: workQueue,
		WorkloadMaterializer:            newProbedWorkloadMaterializer(cypherExec, logger, instruments, neo4jWorkloadSiblingLookup{reader: graphReader}),
		// WorkloadSiblingLookup feeds the #5385 handle ladder in the four
		// provider-asserted consumers (cloud USES, documentation,
		// service-catalog, supply-chain impact). A nil graphReader lists
		// nothing, so every selector resolves as a miss and each writer's
		// exact MATCH stays a no-op — the same posture as the materializer
		// above.
		WorkloadSiblingLookup:              neo4jWorkloadSiblingLookup{reader: graphReader},
		InfrastructurePlatformMaterializer: reducer.NewInfrastructurePlatformMaterializer(cypherExec),
		InfrastructurePlatformLookup:       reducer.GraphInfrastructurePlatformLookup{Graph: graphReader},
		// The value-flow refresh emit gate (#6785) reads each producer's
		// committed edges through the shared graph query runner. A nil
		// graphReader (binaries without a graph read path) leaves the field
		// nil and every gate failed open.
		RefreshAffectedGraph:          graphReader,
		FactLoader:                    factStore,
		CrossScopeHandlers:            buildReducerCrossScopeHandlers(database, graphReader, cypherExec, logger),
		AdmissionDecisionWriter:       admissionDecisionWriter,
		CodeCallIntentWriter:          codeCallIntentWriter,
		GraphProjectionPhasePublisher: graphProjectionStateStore,
		GraphProjectionRepairQueue:    graphProjectionRepairQueue,
		ReadinessLookup:               graphProjectionReadinessLookup,
		ReadinessPrefetch:             graphProjectionReadinessPrefetch,
		BackwardEvidenceInapplicable:  backwardEvidenceInapplicableLookup(database),
		BackwardEvidenceMaxWait:       loadCrossRepoBackwardEvidenceMaxWait(getenv),
		SemanticEntityWriter:          semanticEntityWriter,
		SQLRelationshipEdgeWriter:     edgeWriterForHandlers,
		// Inheritance edges ride the shared-projection intent path (#2867): the
		// handler emits file-scoped per-edge intents plus a per-repo refresh intent
		// to the same shared intent acceptance writer CALLS-adjacent domains use,
		// and the partitioned runner + #2898 refresh fence project them.
		InheritanceIntentWriter: repoDependencyIntentWriter,
		// SQL relationship edges ride the same shared-projection intent path (#2868):
		// the promoted handler emits file-scoped per-edge intents plus a per-repo
		// refresh intent to the shared intent acceptance writer, and the partitioned
		// runner + #2898 refresh fence project them.
		SQLRelationshipIntentWriter: repoDependencyIntentWriter,
		ShellExecIntentWriter:       repoDependencyIntentWriter,
		// Rationale EXPLAINS edges ride the same shared-projection intent path
		// (#2869): the promoted handler emits file-scoped per-edge intents plus a
		// per-repo refresh intent to the shared intent acceptance writer, and the
		// partitioned runner + #2898 refresh fence project them.
		RationaleEdgeIntentWriter:     repoDependencyIntentWriter,
		DocumentationEdgeWriter:       edgeWriterForHandlers,
		CodeownersOwnershipEdgeWriter: edgeWriterForHandlers,
		RationaleEdgeWriter:           edgeWriterForHandlers,
		EvidenceFactLoader:            relationshipStore,
		AssertionLoader:               relationshipStore,
		ResolutionPersister:           relationshipStore,
		// #8294 completion-driven wake: the same store owns the reopened
		// queue rows and the fingerprint table the wake predicate reads.
		DeployableUnitCorrelationWaker: relationshipStore,
		ScopeRepos:                     relationshipStore,
		ResolvedRelationshipLoader:     relationshipStore,
		// #10877 narrowed-read fingerprint recorders: the same store owns
		// the fingerprint tables the reopen gates read.
		WorkloadMaterializationReopenFingerprintRecorder:   relationshipStore,
		ServiceCatalogCorrelationReopenFingerprintRecorder: relationshipStore,
		RepoDependencyIntentWriter:                         repoDependencyIntentWriter,
		RepoDependencyEdgeWriter:                           edgeWriterForHandlers,
		WorkloadDependencyEdgeWriter:                       edgeWriterForHandlers,
		SubmodulePinEdgeWriter:                             edgeWriterForHandlers,
		GenerationCheck:                                    postgres.NewGenerationFreshnessCheck(database),
		ActiveGeneration:                                   postgres.NewActiveGenerationID(database),
		PriorGenerationCheck:                               postgres.NewPriorGenerationCheck(database),
		PriorGeneration:                                    postgres.NewPriorGenerationID(database),
		Tracer:                                             tracer,
		Instruments:                                        instruments,
		CloudResourceNodeWriter:                            graphWriters.cloudResourceNode,
		EC2InstanceNodeWriter:                              graphWriters.ec2InstanceNode,
		CloudResourceNodeRetracter:                         graphWriters.cloudResourceRetracter,
		EC2InstanceNodeRetracter:                           graphWriters.ec2InstanceRetracter,
		CloudResourceEdgeWriter:                            graphWriters.cloudResourceEdge,
		CloudResourceContainerImageEdgeWriter:              graphWriters.cloudResourceContainerImageEdge,
		CloudResourceOwnershipEdgeWriter:                   graphWriters.cloudResourceOwnership,
		CloudResourceOwnershipWorkflowLookup:               pgcloudownership.NewWorkflowImageStore(database, 0),
		CloudResourceOwnershipDeployTargetLookup:           pgcloudownership.NewWorkflowImageStore(database, 0),
		CloudResourceOwnershipEvidenceReader:               cloudownership.Neo4jEvidenceReader{Graph: graphReader},
		AppliedAsEdgeWriter:                                graphWriters.appliedAsEdge,
		TerraformStateCloudARNLookup:                       tfstateCloudARNLookup,
		TerraformStateNodeExistence:                        tfstatecloud.GraphStateNodeExistenceLookup{Graph: graphReader},
		TerraformStateCrossStackLookup:                     terraformStateCrossStackLookupFor(database, instruments, logger),
		TerraformStateCrossStackEdgeWriter:                 graphWriters.appliedCrossStackEdge,
		DNSRecordStore:                                     clouddns.NewStore(database),
		DNSRecordGraphWriter:                               graphWriters.dnsRecord,
		CloudflareOriginLookup:                             pgcloudflare.NewOriginCandidateStore(database),
		CloudflareGraphWriter:                              graphWriters.cloudflare,
		CloudSecurityFindingResourceLookup:                 securityFindingResourceLookup(graphReader),
		CloudSecurityFindingGraphWriter:                    graphWriters.cloudSecurityFinding,
		CloudSecurityFindingDelegatedAdminAccounts:         delegatedAdminAccounts,
		CloudPostureStore:                                  pgcloudposture.NewPostureStore(database),
		CloudPostureSnapshotStore:                          pgcloudposture.NewSnapshotStore(database),
		CloudPostureFindingStore:                           pgcloudposture.NewFindingStore(database),
		CloudPostureTrustedAdvisorChecksStore:              pgcloudposture.NewTrustedAdvisorStore(database),
		CloudPostureTrustedAdvisorResourcesStore:           pgcloudposture.NewTrustedAdvisorStore(database),
		CloudPostureAccountMetadataStore:                   pgcloudposture.NewAccountMetadataStore(database),
		CloudPostureExposureProjector:                      cloudPostureExposureProjector(graphReader, database),
		ContainerImageExistence:                            containerimage.GraphContainerImageExistenceLookup{Graph: graphReader},
		GCPCloudResourceEdgeWriter:                         graphWriters.gcpCloudResourceEdge,
		AzureCloudResourceEdgeWriter:                       graphWriters.azureCloudResourceEdge,
		WorkloadCloudRelationshipEdgeWriter:                graphWriters.workloadCloudRelationshipEdge,
		// Workload↔ECS-service binding (#9661): the global declaration
		// census plus per-workload instance environments feed the
		// declaration-binding section of the workload-cloud handler. A nil
		// graphReader disables the instance leg; the census always reads.
		ECSBindingDeclarationCensus:     postgres.NewECSBindingDeclarationCensusStore(database, 0),
		ECSBindingTfstateLookup:         ecsBindingTfstateLookupFor(database),
		ECSBindingInstanceEnvironments:  neo4jECSBindingInstanceLookup{reader: graphReader},
		SecurityGroupEndpointNodeWriter: graphWriters.securityGroupEndpointNode,
		SecurityGroupRuleNodeWriter:     graphWriters.securityGroupReachability,
		SecurityGroupReachabilityWriter: graphWriters.securityGroupReachability,
		VPCLateralReachabilityWriter:    graphWriters.vpcLateralReachability,
		IAMEscalationEdgeWriter:         graphWriters.iamEscalationEdge,
		IAMCanPerformEdgeWriter:         graphWriters.iamCanPerformEdge,
		IAMBroadGrantWriter:             graphWriters.iamBroadGrant,
		ObservabilityCoverageEdgeWriter: graphWriters.observabilityCoverageEdge,
		// ProjectedSourceLedger (issue #4858, #4881) is shared by the AWS,
		// Azure, GCP relationship, observability-coverage, and
		// security-group-reachability handlers above; each handler keys its
		// own ledger rows by its distinct evidence_source string, so one store
		// instance is enough. This is the same projectedSourceEdgeStore
		// instance the ProjectedSourceEdgeBackfiller above seeded at startup,
		// mirroring the code-interproc ledger wiring
		// (taintstore.NewCodeInterprocProjectedEdgeStore) constructed earlier.
		ProjectedSourceLedger:              projectedSourceEdgeStore,
		IAMCanAssumeEdgeWriter:             graphWriters.iamCanAssumeEdge,
		S3LogsToEdgeWriter:                 graphWriters.s3LogsToEdge,
		UnifiedLogsToWriter:                graphWriters.unifiedLogsTo,
		S3ExternalPrincipalGrantWriter:     graphWriters.s3ExternalPrincipalGrant,
		RDSPostureNodeWriter:               graphWriters.rdsPostureNode,
		EC2InstanceIdentityNodeWriter:      graphWriters.ec2InstanceIdentityNode,
		EC2UsesProfileEdgeWriter:           graphWriters.ec2UsesProfileEdge,
		IAMInstanceProfileRoleEdgeWriter:   graphWriters.iamInstanceProfileRoleEdge,
		EC2InternetExposureNodeWriter:      graphWriters.ec2InternetExposureNode,
		IndirectExposureWriter:             graphWriters.indirectExposure,
		ToxicCombinationWriter:             toxicCombinationReducerAdapter{writer: graphWriters.toxicCombination},
		EC2BlockDeviceKMSPostureNodeWriter: graphWriters.ec2BlockDeviceKMSPostureNode,
		S3InternetExposureNodeWriter:       graphWriters.s3InternetExposureNode,
		// SSM host inventory (eshu-hq/eshu#9558): without explicit
		// freshness bounds the domain stays unwired and SSM intents drain
		// unprojected rather than projecting under unbounded rules.
		SSMHostGraphWriter:                    ssmHostGraphWriterAdapter{writer: graphWriters.ssmHostInventory},
		SSMHostBounds:                         loadSSMHostBounds(getenv),
		ContainerImageIdentityWriter:          containerImageIdentityWriterFor(database),
		ContainerImageIdentityGenerationCheck: postgres.NewGenerationFreshnessCheck(database),
		// The reopen epoch record (#10878): the epoch loader is the same
		// fact store the handler reads, so the recorded epoch is the set
		// the run classified; the recorder is claim-fenced on the run.
		ContainerImageIdentityEpochLoader:    factStore,
		ContainerImageIdentityReopenRecorder: postgres.NewIngestionStore(database),
		// PackageProvenanceEdgeWriter / ContainerImageProvenanceEdgeWriter
		// (issue #5457) and ContainerImageDerivedFromEdgeWriter (issue #5460)
		// share one ProvenanceEdgeWriter instance -- it implements all three
		// narrower reducer interfaces.
		PackageProvenanceEdgeWriter:         graphWriters.provenanceEdge,
		ContainerImageProvenanceEdgeWriter:  graphWriters.provenanceEdge,
		ContainerImageDerivedFromEdgeWriter: graphWriters.provenanceEdge,
		CICDRunCorrelationWriter:            newCICDRunCorrelationWriter(database),
		SupplyChainReadModelProjector:       newSupplyChainReadModelProjector(database, instruments),
		WorkItemReadModelWriter:             newWorkItemReadModelWriter(database),
		GCPIAMBindingReadModelWriter:        newGCPIAMBindingReadModelWriter(database),
		VaultInventoryProjector:             newVaultInventoryProjector(database, factStore, instruments),
		SupplyChainGraphProjector:           newSupplyChainGraphProjector(graphWriters, instruments),
		WorkItemGraphProjector:              newWorkItemGraphProjector(database, graphWriters, instruments),
		IncidentFindingProjector:            newIncidentFindingProjector(database, graphWriters, graphReader, instruments),
		DocumentGraphProjector:              newDocumentGraphProjector(graphWriters, instruments),
		AdvisoryGroupImpactWriter:           graphWriters.supplyChain,
		ServiceCatalogCorrelationWriter: servicecatalog.PostgresServiceCatalogCorrelationWriter{
			DB: database,
		},
		ServiceMaterializationWriter:       serviceMaterializationWriter,
		ServiceDocumentationEvidenceLoader: serviceDocumentationEvidenceLoader,
		ServiceIncidentEvidenceLoader:      serviceIncidentEvidenceLoader,
		// ServiceRuntimeInstanceLoader sources the runtime evidence family (#1986)
		// from the graph's WorkloadInstance/Platform nodes per correlated
		// service's repository. It is wired only alongside
		// ServiceMaterializationWriter so the runtime family stays additive; it
		// anchors on workload_instance_repo_id, once per correlation intent.
		ServiceRuntimeInstanceLoader: reducer.GraphServiceRuntimeInstanceLoader{Graph: graphReader},
		// ServiceRuntimeProducerReadiness fences that read on in-flight
		// workload_materialization work at each repository's active generation (#7816).
		ServiceRuntimeProducerReadiness: producerreadiness.Store{DB: database},
		// ServiceVulnerabilityAdvisoryLoader sources the vulnerabilities evidence
		// family (#1990, #2127) from active reducer_supply_chain_impact_finding facts
		// on each correlated service's repository (repository_id-scoped, additive).
		ServiceVulnerabilityAdvisoryLoader: factStore,
		ObservabilityCoverageCorrelationWriter: obscoverage.PostgresObservabilityCoverageCorrelationWriter{
			DB: database,
		},
		ObservabilityAssetsProjector: obsassets.NewProjector(pgobs.NewStore(database), instruments),
		// #12236: the same ObservabilityCoverageEdgeWriter instance also
		// implements WriteObservabilityTopology, so the correlation
		// handler materializes the Neo4j observability topology for every
		// observability.* generation (the materialization domain's claim
		// gate never opens for observability-only scopes).
		ObservabilityTopologyWriter: graphWriters.observabilityCoverageEdge,
		PackageWriter: correlation.PostgresPackageWriter{
			DB: database,
		},
		DriftHandlers:               buildReducerDriftHandlers(database, tracer, instruments, logger, getenv),
		SearchDocumentHandlers:      buildReducerSearchDocumentHandlers(database, instruments, tracer, logger),
		CloudInventoryHandlers:      cloudInventoryHandlers,
		KubernetesHandlers:          buildReducerKubernetesHandlers(database, factStore, graphWriters, graphReader, instruments),
		CrossplaneHandlers:          buildReducerCrossplaneHandlers(database, graphWriters, graphReader),
		SupplyChainSecurityHandlers: withSupplyChainImpactStage2BFlags(buildReducerSupplyChainSecurityHandlers(database, *factStore, secretsIAMGraphWriter, presence, instruments), getenv),
		IncidentRoutingHandlers:     buildReducerIncidentRoutingHandlers(database, *factStore, graphWriters, instruments),
		CodeEvidenceHandlers:        buildReducerCodeEvidenceHandlers(database, *factStore, graphWriters, graphReader, logger),
	})
	if err != nil {
		return reducer.Service{}, err
	}
	serviceExecutor := leaseExpiryBarrier.wrapReducer(executor)

	// graphReader already satisfies OrphanSweepReader (readport.GraphQuery.Run has
	// the same shape) and is the same read port graphOrphanSweepRunnerFor uses.
	edgeWriter := newSharedProjectionEdgeWriter(neo4jExec, neo4jBatchSize(getenv),
		instruments, logger, graphReader, codeCallEdgeBatchSize, codeCallEdgeGroupBatchSize,
		inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize)
	edgeWriter.SQLRelationshipSequentialWrites = graphBackend == runtimecfg.GraphBackendNornicDB
	edgeWriter.RepoDependencyRetractStatementTiming = repoDependencyRetractStatementTiming

	reducerGraphDrain := reducerGraphDrainFor(projectorDrainGate, database)

	var configArtifactWalker *artifacts.Runner
	if maintenanceEnabled {
		configArtifactWalker, err = configArtifactWalkerRunnerFor(ctx, getenv, database, tracer, instruments, logger)
		if err != nil {
			return reducer.Service{}, err
		}
		if gate != nil && configArtifactWalker != nil {
			configArtifactWalker.Gate = gate
		}
	}

	winnersMaintainer, err := supplyChainImpactWinnersMaintainerFor(database, intentStore, getenv, tracer, instruments, logger)
	if err != nil {
		return reducer.Service{}, err
	}
	batchClaimSize := loadReducerBatchClaimSize(getenv, workers, graphBackend)
	var workWakeDSN string
	if pgCfg, pgErr := runtimecfg.LoadPostgresConfig(getenv); pgErr == nil {
		workWakeDSN = pgCfg.DSN
	}
	workWakeListener, fallbackPoll, err := postgreswake.NewListenerFromEnv(
		getenv, workWakeDSN, postgreswake.StageReducer,
		postgreswake.ReducerListenChannels(reducerDomainStrings(claimDomains)),
		instruments, logger,
	)
	if err != nil {
		return reducer.Service{}, fmt.Errorf("configure reducer work wake: %w", err)
	}
	var workWake reducer.WorkWakeSource
	if workWakeListener != nil {
		workWake = workWakeListener
	}
	service := reducer.Service{
		PollInterval:                       time.Second,
		WorkWake:                           workWake,
		FallbackPollInterval:               fallbackPoll,
		WorkSource:                         workQueue,
		Executor:                           serviceExecutor,
		WorkSink:                           workQueue,
		Heartbeater:                        workQueue,
		HeartbeatInterval:                  reducerHeartbeatInterval,
		HandlerTimeout:                     handlerTimeout,
		HandlerTimeoutOverrides:            handlerTimeoutOverrides,
		SharedProjectionEdgeWriter:         edgeWriter,
		SupplyChainImpactWinnersMaintainer: winnersMaintainer,
		AdvisoryCatalogRollupMaintainer:    advisoryCatalogRollupMaintainerFor(database, intentStore, getenv, tracer, instruments, logger),
		QuarantineWriter:                   postgres.NewReducerInputInvalidFactStore(database),
		IsDeferredFailureClass:             postgres.IsNonCountingReducerRetryFailureClass,
		RetryMaxAttempts:                   retryCfg.MaxAttempts,
		Workers:                            workers,
		MaintenanceOnly:                    workers == 0,
		BatchClaimSize:                     batchClaimSize,
		BatchPrefetchDepth:                 loadReducerBatchPrefetchDepth(getenv, workers, batchClaimSize),
		Tracer:                             tracer,
		Instruments:                        instruments,
		Logger:                             logger,
	}
	if !maintenanceEnabled {
		return service, nil
	}
	service.SharedProjectionRunner = &worker.Runner{
		IntentReader:           intentStore,
		LeaseManager:           intentStore,
		EdgeWriter:             edgeWriter,
		AcceptedGen:            postgres.NewAcceptedGenerationLookup(database),
		AcceptedGenPrefetch:    acceptedGenerationPrefetch,
		ReadinessLookup:        graphProjectionReadinessLookup,
		ReadinessPrefetch:      graphProjectionReadinessPrefetch,
		EndpointPresenceLookup: presence.handlesRouteLookup,
		RefreshFenceLookup:     intentStore,
		FirstProjectionLookup:  intentStore,
		UnroutableWriter:       postgres.NewSharedProjectionUnroutableIntentStore(database),
		Config:                 sharedCfg,
		Tracer:                 tracer,
		Instruments:            instruments,
		Logger:                 logger,
	}
	collectorEvidenceStore := postgres.NewCollectorEvidenceSummaryStore(database)
	service.CollectorEvidenceSummaryMaintainer = &evidence.Maintainer{
		Rebuilder: collectorEvidenceStore, Refresher: collectorEvidenceStore,
		Freshness: collectorEvidenceStore, FullFreshness: collectorEvidenceStore,
		LeaseManager: intentStore, LeaseOwner: defaultCollectorEvidenceSummaryLeaseOwner(),
		Logger: logger,
	}
	if gate != nil {
		service.CollectorEvidenceSummaryMaintainer.Gate = gate
	}
	service.CodeCallProjectionRunner = &projection.Runner{
		IntentReader:        intentStore,
		LeaseManager:        intentStore,
		EdgeWriter:          edgeWriter,
		UnroutableWriter:    postgres.NewSharedProjectionUnroutableIntentStore(database),
		AcceptedGen:         postgres.NewAcceptedGenerationLookup(database),
		AcceptedGenPrefetch: acceptedGenerationPrefetch,
		ReadinessLookup:     graphProjectionReadinessLookup,
		ReadinessPrefetch:   graphProjectionReadinessPrefetch,
		ReducerGraphDrain:   reducerGraphDrain,
		CanonicalQuiescence: postgres.NewReducerGraphDrain(database),
		Config:              codeCallCfg,
		Tracer:              tracer,
		Instruments:         instruments,
		Logger:              logger,
	}
	service.RepoDependencyProjectionRunner = newRepoDependencyProjectionRunner(
		intentStore, database, edgeWriter, workQueue,
		relationshipGenerationActive, acceptedGenerationPrefetch,
		graphProjectionReadinessPrefetch,
		repoDependencyCfg, tracer, instruments, logger,
	)
	service.CodeReachabilityProjectionRunner = codeReachabilityProjectionRunnerFor(database, sharedCfg, workers, getenv, instruments, logger)
	service.GraphProjectionPhaseRepairer = graphProjectionPhaseRepairerFor(
		graphProjectionRepairQueue, database, graphProjectionStateStore, repairCfg, clk, instruments, logger,
	)
	service.GenerationRetentionRunner = generationRetentionRunner
	service.ChangedSinceLinkRunner = changedSinceLinkRunnerFor(getenv, database, tracer, instruments, logger)
	if gate != nil && service.ChangedSinceLinkRunner != nil {
		service.ChangedSinceLinkRunner.Gate = gate
	}
	service.InfraInventoryReconcileRunner = infraInventoryReconcileRunnerFor(getenv, database, tracer, instruments, logger)
	if gate != nil && service.InfraInventoryReconcileRunner != nil {
		service.InfraInventoryReconcileRunner.Gate = gate
	}
	service.CloudResourceOriginBackfillRunner = cloudResourceOriginBackfillRunnerFor(database, logger, gate)
	service.ConfigArtifactWalkerRunner = configArtifactWalker
	service.GenerationLivenessRunner = generationLivenessRunner
	service.PoisonLivenessRunner = poisonLivenessRunner
	service.ActivationObligationRunner = runners.obligation
	service.ProducerActivationRunner = runners.producer
	service.GraphOrphanSweepRunner = graphOrphanSweepRunner
	service.ScopeRetirementRunner = scopeRetirementRunner
	retirementGraphDeps, err := repositoryRetirementGraphDepsFor(
		getenv, database, edgeWriter, neo4jExec, graphReader, graphWriters,
		cypherExec, semanticEntityExecutor, graphBackend,
		graphadapter.SharedProjectionEvidenceSource(sharedCfg),
	)
	if err != nil {
		return reducer.Service{}, err
	}
	service.RepositoryRetirementRunner, err = repositoryRetirementRunnerFor(getenv, database, retirementGraphDeps, instruments, nil, logger)
	if err != nil {
		return reducer.Service{}, err
	}
	if gate != nil && service.RepositoryRetirementRunner != nil {
		service.RepositoryRetirementRunner.Gate = gate
	}
	service.CodeValueFlowStaleCleanupRunner = codeValueFlowStaleCleanupRunner
	service.SearchVectorBuildRunner = searchVectorBuildRunner
	service.CrossScopeCompletionRunner = &reducer.CrossScopeCompletionRunner{
		Queue:       newCrossScopeCompletionStore(database, logger),
		LeaseOwner:  defaultCrossScopeCompletionLeaseOwner(),
		Logger:      logger,
		Instruments: instruments,
	}
	return service, nil
}

// reducerDomainStrings lives in main_helpers.go to keep this file within the
// repo file-size budget.

// newSupplyChainReadModelProjector builds the #12257 supply-chain read model
// projector over the transactional Postgres store.
func newSupplyChainReadModelProjector(database db.ExecQueryer, instruments *telemetry.Instruments) *supplyreadmodel.Projector {
	return supplyreadmodel.NewProjector(pgsupply.NewStore(database), instruments)
}

// newSupplyChainGraphProjector builds the #12258 supply-chain graph projector
// over the canonical Neo4j supply-chain writer.
func newSupplyChainGraphProjector(writers canonicalGraphWriters, instruments *telemetry.Instruments) *graphmodel.Projector {
	return graphmodel.NewProjector(writers.supplyChain, instruments)
}
