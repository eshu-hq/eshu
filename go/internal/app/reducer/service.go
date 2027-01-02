// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/trace"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/ifa"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	maintgate "github.com/eshu-hq/eshu/go/internal/reducer/maintenance/gate"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	postgreswake "github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type reducerServiceBootstrapConfig struct {
	graphBackend           runtimecfg.GraphBackend
	searchKey              search.Dialect
	claimDomains           []reducercontract.Domain
	delegatedAdminAccounts map[string]struct{}
	maintenanceEnabled     bool
	workers                int
	maintCfgs              maintenanceRunnerConfigs
	rulePacks              []rulepack.CompiledPack
}

func loadReducerServiceBootstrapConfig(
	ctx context.Context,
	database db.ExecQueryer,
	getenv func(string) string,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
	gate *maintgate.Gate,
) (reducerServiceBootstrapConfig, error) {
	graphBackend, searchKey, err := appgraph.LoadBackend(getenv)
	if err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	rulePacks, err := loadRulePacks(getenv)
	if err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	claimDomains, err := loadReducerClaimDomains(getenv)
	if err != nil {
		return reducerServiceBootstrapConfig{}, fmt.Errorf("load reducer claim domains: %w", err)
	}
	delegatedAdminAccounts, err := loadDelegatedAdminAccounts(getenv)
	if err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	maintenanceEnabled, err := maintenance.LoadReducerMaintenanceEnabled(getenv)
	if err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	workers := loadReducerWorkerCount(getenv, graphBackend)
	if err := maintenance.ValidateReducerMaintenanceConfig(getenv, maintenanceEnabled, claimDomains, workers); err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	maintCfgs, err := loadMaintenanceRunnerConfigs(ctx, maintenanceEnabled, claimDomains, database, getenv, logger, instruments, gate)
	if err != nil {
		return reducerServiceBootstrapConfig{}, err
	}
	return reducerServiceBootstrapConfig{
		graphBackend:           graphBackend,
		searchKey:              searchKey,
		claimDomains:           claimDomains,
		delegatedAdminAccounts: delegatedAdminAccounts,
		maintenanceEnabled:     maintenanceEnabled,
		workers:                workers,
		maintCfgs:              maintCfgs,
		rulePacks:              rulePacks,
	}, nil
}

type reducerProjectionStores struct {
	relationshipStore                *pgrel.RelationshipStore
	factStore                        *factstore.FactStore
	graphProjectionStateStore        *phase.GraphProjectionPhaseStateStore
	graphProjectionRepairQueue       *recovery.GraphProjectionPhaseRepairQueueStore
	graphProjectionReadinessLookup   readiness.ReadinessLookup
	graphProjectionReadinessPrefetch readiness.ReadinessPrefetch
}

func newReducerProjectionStores(
	database db.ExecQueryer,
	identityCache *liveness.IdentityEpochCache,
	lsnReader db.LSNFencedReader,
	clk clock.Clock,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) reducerProjectionStores {
	factStore := newReducerFactStore(database, identityCache, instruments, logger)
	if lsnReader != nil {
		factStore = factStore.WithLSNFencedReader(lsnReader)
	}
	return reducerProjectionStores{
		relationshipStore:                pgrel.NewRelationshipStore(database).WithInstruments(instruments),
		factStore:                        factStore,
		graphProjectionStateStore:        phase.NewGraphProjectionPhaseStateStore(database),
		graphProjectionRepairQueue:       configureGraphProjectionRepairQueue(database, clk),
		graphProjectionReadinessLookup:   phase.NewGraphProjectionReadinessLookup(database),
		graphProjectionReadinessPrefetch: phase.NewGraphProjectionReadinessPrefetch(database),
	}
}

func buildReducerServiceWithLSNReader(
	ctx context.Context,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	cypherExec contractwrite.Executor,
	intentStore *intentsstore.SharedIntentStore,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	identityCache *liveness.IdentityEpochCache,
	lsnReader db.LSNFencedReader,
	gate *maintgate.Gate,
) (engine.Service, error) {
	boot, err := loadReducerServiceBootstrapConfig(ctx, database, getenv, logger, instruments, gate)
	if err != nil {
		return engine.Service{}, err
	}

	graphChain, err := ifa.BuildGraphWriteChain(neo4jExec, cypherExec, getenv, instruments, logger)
	if err != nil {
		return engine.Service{}, err
	}
	rawNeo4jExec := graphChain.Raw
	neo4jExec = graphChain.Canonical
	cypherExec = graphChain.Cypher

	codeCallEdgeBatchSize, codeCallEdgeGroupBatchSize := loadCodeCallEdgeWriterTuning(getenv)
	inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize := loadSharedEdgeWriterGroupTuning(getenv)
	edgeWriterForHandlers := appgraph.NewHandlerEdgeWriter(neo4jExec, appgraph.Neo4jBatchSize(getenv), instruments, logger, inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize)
	graphWriters := appgraph.NewCanonicalWriters(neo4jExec, graphReader, appgraph.Neo4jBatchSize(getenv), database, instruments, boot.searchKey)
	secretsIAMGraphWriter, err := handlers.SecretsIAMGraphProjectionWriter(getenv, neo4jExec, appgraph.Neo4jBatchSize(getenv), logger)
	if err != nil {
		return engine.Service{}, err
	}
	presence := appgraph.NewEndpointPresenceWirings(getenv, secretsIAMGraphWriter != nil, database)
	clk := clock.System()
	stores := newReducerProjectionStores(database, identityCache, lsnReader, clk, instruments, logger)

	maintRunners, projectedSourceEdgeStore, semanticEntityExecutor, semanticEntityWriter, err := buildReducerStartupDependencies(
		ctx, boot, getenv, database, rawNeo4jExec, neo4jExec, neo4jReader, graphReader,
		intentStore, stores.relationshipStore, graphWriters, graphChain, tracer, instruments, logger, gate,
	)
	if err != nil {
		return engine.Service{}, err
	}
	retryCfg, projectorDrainGate, handlerTimeout, handlerTimeoutOverrides, err := loadRuntimeClaimSettings(getenv, boot.graphBackend, boot.claimDomains, logger)
	if err != nil {
		return engine.Service{}, err
	}
	workQueue, err := configureReducerQueue(database, retryCfg, boot.claimDomains, getenv, clk, instruments, logger)
	if err != nil {
		return engine.Service{}, err
	}
	if err := reconcileStartupRulePacks(ctx, database, boot.rulePacks, boot.claimDomains, workQueue, graphWriters, clk, logger); err != nil {
		return engine.Service{}, err
	}

	executor, err := engine.NewDefaultRuntime(buildDefaultHandlers(defaultHandlersInput{
		database:                         database,
		cypherExec:                       cypherExec,
		graphReader:                      graphReader,
		edgeWriterForHandlers:            edgeWriterForHandlers,
		graphWriters:                     graphWriters,
		secretsIAMGraphWriter:            secretsIAMGraphWriter,
		presence:                         presence,
		relationshipStore:                stores.relationshipStore,
		factStore:                        stores.factStore,
		graphProjectionStateStore:        stores.graphProjectionStateStore,
		graphProjectionRepairQueue:       stores.graphProjectionRepairQueue,
		graphProjectionReadinessLookup:   stores.graphProjectionReadinessLookup,
		graphProjectionReadinessPrefetch: stores.graphProjectionReadinessPrefetch,
		projectedSourceEdgeStore:         projectedSourceEdgeStore,
		semanticEntityWriter:             semanticEntityWriter,
		workQueue:                        workQueue,
		delegatedAdminAccounts:           boot.delegatedAdminAccounts,
		rulePacks:                        boot.rulePacks,
		getenv:                           getenv,
		tracer:                           tracer,
		instruments:                      instruments,
		logger:                           logger,
	}))
	if err != nil {
		return engine.Service{}, err
	}

	edgeWriter := appgraph.NewSharedProjectionEdgeWriter(neo4jExec, appgraph.Neo4jBatchSize(getenv),
		instruments, logger, codeCallEdgeBatchSize, codeCallEdgeGroupBatchSize,
		inheritanceEdgeGroupBatchSize, sqlRelationshipEdgeGroupBatchSize)
	edgeWriter.RepoDependencyRetractStatementTiming = loadRepoDependencyRetractStatementTiming(getenv)

	service, err := buildBaseReducerService(baseServiceInput{
		database:                database,
		intentStore:             intentStore,
		workQueue:               workQueue,
		serviceExecutor:         graphChain.Barrier.WrapReducer(executor),
		edgeWriter:              edgeWriter,
		retryCfg:                retryCfg,
		claimDomains:            boot.claimDomains,
		workers:                 boot.workers,
		graphBackend:            boot.graphBackend,
		handlerTimeout:          handlerTimeout,
		handlerTimeoutOverrides: handlerTimeoutOverrides,
		getenv:                  getenv,
		tracer:                  tracer,
		instruments:             instruments,
		logger:                  logger,
	})
	if err != nil || !boot.maintenanceEnabled {
		return service, err
	}
	return attachMaintenanceRunners(
		service, maintenanceAttachInput{
			database:                         database,
			intentStore:                      intentStore,
			edgeWriter:                       edgeWriter,
			workQueue:                        workQueue,
			relationshipStore:                stores.relationshipStore,
			graphProjectionStateStore:        stores.graphProjectionStateStore,
			graphProjectionRepairQueue:       stores.graphProjectionRepairQueue,
			graphProjectionReadinessLookup:   stores.graphProjectionReadinessLookup,
			graphProjectionReadinessPrefetch: stores.graphProjectionReadinessPrefetch,
			presence:                         presence,
			neo4jExec:                        neo4jExec,
			graphReader:                      graphReader,
			graphWriters:                     graphWriters,
			cypherExec:                       cypherExec,
			semanticEntityExecutor:           semanticEntityExecutor,
			graphBackend:                     boot.graphBackend,
			projectorDrainGate:               projectorDrainGate,
			workers:                          boot.workers,
			clk:                              clk,
			maintRunners:                     maintRunners,
			getenv:                           getenv,
			tracer:                           tracer,
			instruments:                      instruments,
			logger:                           logger,
			gate:                             gate,
		},
	)
}

func buildReducerStartupDependencies(
	ctx context.Context,
	boot reducerServiceBootstrapConfig,
	getenv func(string) string,
	database db.ExecQueryer,
	rawNeo4jExec sourcecypher.Executor,
	neo4jExec sourcecypher.Executor,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	intentStore *intentsstore.SharedIntentStore,
	relationshipStore *pgrel.RelationshipStore,
	graphWriters appgraph.CanonicalWriters,
	graphChain ifa.GraphWriteChain,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) (maintenanceRunnerSet, valueflow.ProjectedSourceEdgeStore, sourcecypher.Executor, *entity.SemanticEntityWriter, error) {
	var (
		maintRunners maintenanceRunnerSet
		err          error
	)
	if boot.maintenanceEnabled {
		maintRunners, err = buildMaintenanceRunners(
			ctx, boot.maintCfgs, getenv, database, neo4jExec, neo4jReader, graphReader,
			intentStore, relationshipStore, graphWriters, tracer, instruments, logger, gate,
		)
		if err != nil {
			return maintenanceRunnerSet{}, valueflow.ProjectedSourceEdgeStore{}, nil, nil, err
		}
	}
	projectedSourceEdgeStore, err := appgraph.SeedProjectedSourceLedgers(ctx, database, graphReader)
	if err != nil {
		return maintenanceRunnerSet{}, valueflow.ProjectedSourceEdgeStore{}, nil, nil, err
	}
	semanticEntityExecutor := graphChain.Gate.BoundSemanticEntityExecutor(rawNeo4jExec, appgraph.TransactionTimeout(getenv))
	semanticEntityWriter, err := appgraph.SemanticEntityWriterForBackend(semanticEntityExecutor, appgraph.Neo4jBatchSize(getenv), pgingestion.NewGenerationFreshnessCheck(database))
	if err != nil {
		return maintenanceRunnerSet{}, valueflow.ProjectedSourceEdgeStore{}, nil, nil, err
	}
	return maintRunners, projectedSourceEdgeStore, semanticEntityExecutor, semanticEntityWriter, nil
}

func loadRuntimeClaimSettings(
	getenv func(string) string,
	graphBackend runtimecfg.GraphBackend,
	claimDomains []reducercontract.Domain,
	logger *slog.Logger,
) (runtimecfg.RetryPolicyConfig, bool, time.Duration, map[reducercontract.Domain]time.Duration, error) {
	retryCfg, err := loadReducerQueueConfig(getenv)
	if err != nil {
		return runtimecfg.RetryPolicyConfig{}, false, 0, nil, err
	}
	projectorDrainGate, err := loadReducerProjectorDrainGate(getenv, graphBackend)
	if err != nil {
		return runtimecfg.RetryPolicyConfig{}, false, 0, nil, fmt.Errorf("load reducer projector drain gate: %w", err)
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
		return runtimecfg.RetryPolicyConfig{}, false, 0, nil, fmt.Errorf("load reducer handler timeout: %w", err)
	}
	handlerTimeoutOverrides, err := loadReducerHandlerTimeoutOverrides(getenv)
	if err != nil {
		return runtimecfg.RetryPolicyConfig{}, false, 0, nil, fmt.Errorf("load reducer handler timeout overrides: %w", err)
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
		logger.Info("reducer claims restricted to domains", "domains", reducerDomainStrings(claimDomains))
	}
	return retryCfg, projectorDrainGate, handlerTimeout, handlerTimeoutOverrides, nil
}

type baseServiceInput struct {
	database                db.ExecQueryer
	intentStore             *intentsstore.SharedIntentStore
	workQueue               reducerqueue.ReducerQueue
	serviceExecutor         engine.Executor
	edgeWriter              *edgewriter.EdgeWriter
	retryCfg                runtimecfg.RetryPolicyConfig
	claimDomains            []reducercontract.Domain
	workers                 int
	graphBackend            runtimecfg.GraphBackend
	handlerTimeout          time.Duration
	handlerTimeoutOverrides map[reducercontract.Domain]time.Duration
	getenv                  func(string) string
	tracer                  trace.Tracer
	instruments             *telemetry.Instruments
	logger                  *slog.Logger
}

func buildBaseReducerService(in baseServiceInput) (engine.Service, error) {
	winnersMaintainer, err := maintenance.SupplyChainImpactWinnersMaintainerFor(in.database, in.intentStore, in.getenv, in.tracer, in.instruments, in.logger)
	if err != nil {
		return engine.Service{}, err
	}
	batchClaimSize := loadReducerBatchClaimSize(in.getenv, in.workers, in.graphBackend)
	var workWakeDSN string
	if pgCfg, pgErr := runtimecfg.LoadPostgresConfig(in.getenv); pgErr == nil {
		workWakeDSN = pgCfg.DSN
	}
	workWakeListener, fallbackPoll, err := postgreswake.NewListenerFromEnv(
		in.getenv, workWakeDSN, postgreswake.StageReducer,
		postgreswake.ReducerListenChannels(reducerDomainStrings(in.claimDomains)),
		in.instruments, in.logger,
	)
	if err != nil {
		return engine.Service{}, fmt.Errorf("configure reducer work wake: %w", err)
	}
	var workWake engine.WorkWakeSource
	if workWakeListener != nil {
		workWake = workWakeListener
	}
	return engine.Service{
		PollInterval:                       time.Second,
		WorkWake:                           workWake,
		FallbackPollInterval:               fallbackPoll,
		WorkSource:                         in.workQueue,
		Executor:                           in.serviceExecutor,
		WorkSink:                           in.workQueue,
		Heartbeater:                        in.workQueue,
		HeartbeatInterval:                  reducerHeartbeatInterval,
		HandlerTimeout:                     in.handlerTimeout,
		HandlerTimeoutOverrides:            in.handlerTimeoutOverrides,
		SharedProjectionEdgeWriter:         in.edgeWriter,
		SupplyChainImpactWinnersMaintainer: winnersMaintainer,
		AdvisoryCatalogRollupMaintainer:    maintenance.AdvisoryCatalogRollupMaintainerFor(in.database, in.intentStore, in.getenv, in.tracer, in.instruments, in.logger),
		QuarantineWriter:                   observer.NewReducerInputInvalidFactStore(in.database),
		IsDeferredFailureClass:             reducerqueue.IsNonCountingReducerRetryFailureClass,
		RetryMaxAttempts:                   in.retryCfg.MaxAttempts,
		Workers:                            in.workers,
		MaintenanceOnly:                    in.workers == 0,
		BatchClaimSize:                     batchClaimSize,
		BatchPrefetchDepth:                 loadReducerBatchPrefetchDepth(in.getenv, in.workers, batchClaimSize),
		Tracer:                             in.tracer,
		Instruments:                        in.instruments,
		Logger:                             in.logger,
	}, nil
}
