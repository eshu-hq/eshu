// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"

	pgliveness "github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"

	"go.opentelemetry.io/otel/trace"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/cleanup"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/config/artifacts"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/evidence"
	maintgate "github.com/eshu-hq/eshu/go/internal/reducer/maintenance/gate"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/poison"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retire"
	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/vectors"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	collectorstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type maintenanceRunnerConfigs struct {
	generationRetention       maintenance.GenerationRetentionConfig
	generationLiveness        maintenance.GenerationLivenessConfig
	poisonLiveness            maintenance.PoisonLivenessConfig
	graphOrphanSweep          appgraph.OrphanSweepConfig
	codeValueFlowStaleCleanup maintenance.CodeValueFlowStaleCleanupConfig
	searchVectorBuildRunner   *vectors.SearchVectorBuildRunner
}

type maintenanceRunnerSet struct {
	generationRetention       *retention.Runner
	generationLiveness        *liveness.Runner
	activation                maintenance.ActivationRunners
	poisonLiveness            *poison.Runner
	graphOrphanSweep          *orphan.Runner
	scopeRetirement           *retire.Runner
	codeValueFlowStaleCleanup *cleanup.Runner
	configArtifactWalker      *artifacts.Runner
	searchVectorBuild         *vectors.SearchVectorBuildRunner
}

func loadMaintenanceRunnerConfigs(
	ctx context.Context,
	maintenanceEnabled bool,
	claimDomains []reducercontract.Domain,
	database db.ExecQueryer,
	getenv func(string) string,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
	gate *maintgate.Gate,
) (maintenanceRunnerConfigs, error) {
	if !maintenanceEnabled {
		if logger != nil {
			logger.Warn(
				"reducer general maintenance side runners disabled; generation retention, liveness sweep, poison recovery, and status-summary maintenance are off on this lane; at least one reducer lane in production must keep ESHU_REDUCER_MAINTENANCE_ENABLED=true",
				"domains", reducerDomainStrings(claimDomains),
			)
		}
		return maintenanceRunnerConfigs{}, nil
	}
	generationRetentionCfg := maintenance.LoadGenerationRetentionConfig(getenv)
	if err := maintenance.ValidateGenerationRetentionConfig(getenv, generationRetentionCfg); err != nil {
		return maintenanceRunnerConfigs{}, err
	}
	maintenance.LogGenerationRetentionHardCeilingLift(ctx, logger, generationRetentionCfg)
	generationLivenessCfg := maintenance.LoadGenerationLivenessConfig(getenv)
	maintenance.WarnGenerationLivenessProgressWindowClamp(ctx, logger, generationLivenessCfg)
	searchVectorBuildRunner, err := maintenance.SearchVectorBuildRunnerFor(database, getenv, logger, instruments)
	if err != nil {
		return maintenanceRunnerConfigs{}, err
	}
	if gate != nil && searchVectorBuildRunner != nil {
		searchVectorBuildRunner.Gate = gate
	}
	if err := seedSearchVectorScopeState(ctx, searchVectorBuildRunner, database, logger); err != nil {
		return maintenanceRunnerConfigs{}, err
	}
	return maintenanceRunnerConfigs{
		generationRetention:       generationRetentionCfg,
		generationLiveness:        generationLivenessCfg,
		poisonLiveness:            maintenance.LoadPoisonLivenessConfig(getenv),
		graphOrphanSweep:          appgraph.LoadOrphanSweepConfig(getenv),
		codeValueFlowStaleCleanup: maintenance.LoadCodeValueFlowStaleCleanupConfig(getenv),
		searchVectorBuildRunner:   searchVectorBuildRunner,
	}, nil
}

func buildMaintenanceRunners(
	ctx context.Context,
	cfgs maintenanceRunnerConfigs,
	getenv func(string) string,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	intentStore *intentsstore.SharedIntentStore,
	relationshipStore *pgrel.RelationshipStore,
	graphWriters appgraph.CanonicalWriters,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) (maintenanceRunnerSet, error) {
	generationRetentionRunner := maintenance.GenerationRetentionRunnerFor(database, intentStore, cfgs.generationRetention, logger, tracer)
	if generationRetentionRunner != nil {
		generationRetentionRunner.Instruments = instruments
		generationRetentionRunner.Logger = logger
	}
	generationLivenessRunner := maintenance.GenerationLivenessRunnerFor(database, cfgs.generationLiveness)
	if generationLivenessRunner != nil {
		generationLivenessRunner.Instruments = instruments
		generationLivenessRunner.Logger = logger
	}
	activationRunners, err := maintenance.ActivationRunnersFor(getenv, database, tracer, instruments, logger)
	if err != nil {
		return maintenanceRunnerSet{}, err
	}
	poisonLivenessRunner := maintenance.PoisonLivenessRunnerFor(database, cfgs.poisonLiveness)
	if poisonLivenessRunner != nil {
		poisonLivenessRunner.Instruments = instruments
		poisonLivenessRunner.Logger = logger
	}
	graphOrphanSweepRunner := appgraph.OrphanSweepRunnerFor(neo4jExec, graphReader, intentStore, cfgs.graphOrphanSweep, relationshipStore)
	if graphOrphanSweepRunner != nil {
		graphOrphanSweepRunner.Logger = logger
		if gate != nil {
			graphOrphanSweepRunner.Gate = gate
		}
	}
	scopeRetirementRunner := appgraph.ScopeRetirementRunnerFor(database, neo4jReader, gate, logger)
	codeValueFlowStaleCleanupRunner := maintenance.CodeValueFlowStaleCleanupRunnerFor(
		database,
		graphWriters.CodeTaintEvidence,
		graphWriters.CodeTaintEvidence,
		graphWriters.CodeInterprocEvidence,
		graphWriters.CodeInterprocEvidence,
		intentStore,
		cfgs.codeValueFlowStaleCleanup,
	)
	if codeValueFlowStaleCleanupRunner != nil {
		codeValueFlowStaleCleanupRunner.Logger = logger
		if gate != nil {
			codeValueFlowStaleCleanupRunner.Gate = gate
		}
	}
	configArtifactWalker, err := maintenance.ConfigArtifactWalkerRunnerFor(ctx, getenv, database, tracer, instruments, logger)
	if err != nil {
		return maintenanceRunnerSet{}, err
	}
	if gate != nil && configArtifactWalker != nil {
		configArtifactWalker.Gate = gate
	}
	return maintenanceRunnerSet{
		generationRetention:       generationRetentionRunner,
		generationLiveness:        generationLivenessRunner,
		activation:                activationRunners,
		poisonLiveness:            poisonLivenessRunner,
		graphOrphanSweep:          graphOrphanSweepRunner,
		scopeRetirement:           scopeRetirementRunner,
		codeValueFlowStaleCleanup: codeValueFlowStaleCleanupRunner,
		configArtifactWalker:      configArtifactWalker,
		searchVectorBuild:         cfgs.searchVectorBuildRunner,
	}, nil
}

type maintenanceAttachInput struct {
	database                         db.ExecQueryer
	intentStore                      *intentsstore.SharedIntentStore
	edgeWriter                       *edgewriter.EdgeWriter
	workQueue                        reducerqueue.ReducerQueue
	relationshipStore                *pgrel.RelationshipStore
	graphProjectionStateStore        *phase.GraphProjectionPhaseStateStore
	graphProjectionRepairQueue       *recovery.GraphProjectionPhaseRepairQueueStore
	graphProjectionReadinessLookup   readiness.ReadinessLookup
	graphProjectionReadinessPrefetch readiness.ReadinessPrefetch
	presence                         appgraph.EndpointPresenceWirings
	neo4jExec                        sourcecypher.Executor
	graphReader                      readport.GraphQuery
	graphWriters                     appgraph.CanonicalWriters
	cypherExec                       contractwrite.Executor
	semanticEntityExecutor           sourcecypher.Executor
	graphBackend                     runtimecfg.GraphBackend
	projectorDrainGate               bool
	workers                          int
	clk                              clock.Clock
	maintRunners                     maintenanceRunnerSet
	getenv                           func(string) string
	tracer                           trace.Tracer
	instruments                      *telemetry.Instruments
	logger                           *slog.Logger
	gate                             *maintgate.Gate
}

func attachMaintenanceRunners(service engine.Service, in maintenanceAttachInput) (engine.Service, error) {
	sharedCfg := worker.LoadConfig(in.getenv)
	sharedCfg.LeaseOwner = loadSharedProjectionLeaseOwner(in.getenv)
	codeCallCfg := loadCodeCallProjectionConfig(in.getenv)
	repoDependencyCfg := loadRepoDependencyProjectionConfig(in.getenv, in.graphBackend)
	repairCfg := loadGraphProjectionPhaseRepairConfig(in.getenv)
	acceptedGenerationPrefetch := pgliveness.NewAcceptedGenerationPrefetch(in.database)
	relationshipGenerationActive := pgrel.NewRelationshipGenerationActiveLookup(in.relationshipStore)

	service.SharedProjectionRunner = &worker.Runner{
		IntentReader:           in.intentStore,
		LeaseManager:           in.intentStore,
		EdgeWriter:             in.edgeWriter,
		AcceptedGen:            pgliveness.NewAcceptedGenerationLookup(in.database),
		AcceptedGenPrefetch:    acceptedGenerationPrefetch,
		ReadinessLookup:        in.graphProjectionReadinessLookup,
		ReadinessPrefetch:      in.graphProjectionReadinessPrefetch,
		EndpointPresenceLookup: in.presence.HandlesRouteLookup,
		RefreshFenceLookup:     in.intentStore,
		FirstProjectionLookup:  in.intentStore,
		UnroutableWriter:       intentsstore.NewSharedProjectionUnroutableIntentStore(in.database),
		Config:                 sharedCfg,
		Tracer:                 in.tracer,
		Instruments:            in.instruments,
		Logger:                 in.logger,
	}
	collectorEvidenceStore := collectorstore.NewCollectorEvidenceSummaryStore(in.database)
	service.CollectorEvidenceSummaryMaintainer = &evidence.Maintainer{
		Rebuilder: collectorEvidenceStore, Refresher: collectorEvidenceStore,
		Freshness: collectorEvidenceStore, FullFreshness: collectorEvidenceStore,
		LeaseManager: in.intentStore, LeaseOwner: defaultCollectorEvidenceSummaryLeaseOwner(),
		Logger: in.logger,
	}
	if in.gate != nil {
		service.CollectorEvidenceSummaryMaintainer.Gate = in.gate
	}
	service.CodeCallProjectionRunner = &projection.Runner{
		IntentReader:        in.intentStore,
		LeaseManager:        in.intentStore,
		EdgeWriter:          in.edgeWriter,
		UnroutableWriter:    intentsstore.NewSharedProjectionUnroutableIntentStore(in.database),
		AcceptedGen:         pgliveness.NewAcceptedGenerationLookup(in.database),
		AcceptedGenPrefetch: acceptedGenerationPrefetch,
		ReadinessLookup:     in.graphProjectionReadinessLookup,
		ReadinessPrefetch:   in.graphProjectionReadinessPrefetch,
		ReducerGraphDrain:   reducerGraphDrainFor(in.projectorDrainGate, in.database),
		CanonicalQuiescence: observer.NewReducerGraphDrain(in.database),
		Config:              codeCallCfg,
		Tracer:              in.tracer,
		Instruments:         in.instruments,
		Logger:              in.logger,
	}
	service.RepoDependencyProjectionRunner = newRepoDependencyProjectionRunner(
		in.intentStore, in.database, in.edgeWriter, in.workQueue,
		relationshipGenerationActive, acceptedGenerationPrefetch,
		in.graphProjectionReadinessPrefetch,
		repoDependencyCfg, in.tracer, in.instruments, in.logger,
	)
	service.CodeReachabilityProjectionRunner = codeReachabilityProjectionRunnerFor(in.database, sharedCfg, in.workers, in.getenv, in.instruments, in.logger)
	service.GraphProjectionPhaseRepairer = graphProjectionPhaseRepairerFor(
		in.graphProjectionRepairQueue, in.database, in.graphProjectionStateStore, repairCfg, in.clk, in.instruments, in.logger,
	)
	service.GenerationRetentionRunner = in.maintRunners.generationRetention
	service.ChangedSinceLinkRunner = maintenance.ChangedSinceLinkRunnerFor(in.getenv, in.database, in.tracer, in.instruments, in.logger)
	if in.gate != nil && service.ChangedSinceLinkRunner != nil {
		service.ChangedSinceLinkRunner.Gate = in.gate
	}
	service.InfraInventoryReconcileRunner = maintenance.InfraInventoryReconcileRunnerFor(in.getenv, in.database, in.tracer, in.instruments, in.logger)
	if in.gate != nil && service.InfraInventoryReconcileRunner != nil {
		service.InfraInventoryReconcileRunner.Gate = in.gate
	}
	service.CloudResourceOriginBackfillRunner = maintenance.CloudResourceOriginBackfillRunnerFor(in.database, in.logger, in.gate)
	service.ConfigArtifactWalkerRunner = in.maintRunners.configArtifactWalker
	service.GenerationLivenessRunner = in.maintRunners.generationLiveness
	service.PoisonLivenessRunner = in.maintRunners.poisonLiveness
	service.ActivationObligationRunner = in.maintRunners.activation.Obligation
	service.ProducerActivationRunner = in.maintRunners.activation.Producer
	service.GraphOrphanSweepRunner = in.maintRunners.graphOrphanSweep
	service.ScopeRetirementRunner = in.maintRunners.scopeRetirement
	retirementGraphDeps, err := appgraph.RepositoryRetirementGraphDepsFor(
		in.getenv, in.database, in.edgeWriter, in.neo4jExec, in.graphReader, in.graphWriters,
		in.cypherExec, in.semanticEntityExecutor, in.graphBackend,
		graphadapter.SharedProjectionEvidenceSource(sharedCfg),
	)
	if err != nil {
		return engine.Service{}, err
	}
	service.RepositoryRetirementRunner, err = appgraph.RepositoryRetirementRunnerFor(in.getenv, in.database, retirementGraphDeps, in.instruments, nil, in.logger)
	if err != nil {
		return engine.Service{}, err
	}
	if in.gate != nil && service.RepositoryRetirementRunner != nil {
		service.RepositoryRetirementRunner.Gate = in.gate
	}
	service.CodeValueFlowStaleCleanupRunner = in.maintRunners.codeValueFlowStaleCleanup
	service.SearchVectorBuildRunner = in.maintRunners.searchVectorBuild
	service.CrossScopeCompletionRunner = &engine.CrossScopeCompletionRunner{
		Queue:       newCrossScopeCompletionStore(in.database, in.logger),
		LeaseOwner:  defaultCrossScopeCompletionLeaseOwner(),
		Logger:      in.logger,
		Instruments: in.instruments,
	}
	return service, nil
}
