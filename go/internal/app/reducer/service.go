// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/trace"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/ifa"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

type reducerServiceBootstrapConfig struct {
	graphBackend           runtimecfg.GraphBackend
	searchKey              search.Dialect
	claimDomains           []reducercontract.Domain
	delegatedAdminAccounts map[string]struct{}
	maintenanceEnabled     bool
	workers                int
	maintCfgs              maintenanceRunnerConfigs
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
	}, nil
}

type reducerProjectionStores struct {
	relationshipStore                *postgres.RelationshipStore
	factStore                        *postgres.FactStore
	graphProjectionStateStore        *postgres.GraphProjectionPhaseStateStore
	graphProjectionRepairQueue       *postgres.GraphProjectionPhaseRepairQueueStore
	graphProjectionReadinessLookup   gpphase.ReadinessLookup
	graphProjectionReadinessPrefetch gpphase.ReadinessPrefetch
}

func newReducerProjectionStores(
	database db.ExecQueryer,
	identityCache *postgres.IdentityEpochCache,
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
		relationshipStore:                postgres.NewRelationshipStore(database).WithInstruments(instruments),
		factStore:                        factStore,
		graphProjectionStateStore:        postgres.NewGraphProjectionPhaseStateStore(database),
		graphProjectionRepairQueue:       configureGraphProjectionRepairQueue(database, clk),
		graphProjectionReadinessLookup:   postgres.NewGraphProjectionReadinessLookup(database),
		graphProjectionReadinessPrefetch: postgres.NewGraphProjectionReadinessPrefetch(database),
	}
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
	boot, err := loadReducerServiceBootstrapConfig(ctx, database, getenv, logger, instruments, gate)
	if err != nil {
		return reducer.Service{}, err
	}

	graphChain, err := ifa.BuildGraphWriteChain(neo4jExec, cypherExec, getenv, instruments, logger)
	if err != nil {
		return reducer.Service{}, err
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
		return reducer.Service{}, err
	}
	presence := appgraph.NewEndpointPresenceWirings(getenv, secretsIAMGraphWriter != nil, database)
	clk := clock.System()
	stores := newReducerProjectionStores(database, identityCache, lsnReader, clk, instruments, logger)

	var maintRunners maintenanceRunnerSet
	if boot.maintenanceEnabled {
		maintRunners, err = buildMaintenanceRunners(
			ctx, boot.maintCfgs, getenv, database, neo4jExec, neo4jReader, graphReader,
			intentStore, stores.relationshipStore, graphWriters, tracer, instruments, logger, gate,
		)
		if err != nil {
			return reducer.Service{}, err
		}
	}
	projectedSourceEdgeStore, err := appgraph.SeedProjectedSourceLedgers(database, graphReader)
	if err != nil {
		return reducer.Service{}, err
	}
	semanticEntityExecutor := graphChain.Gate.BoundSemanticEntityExecutor(rawNeo4jExec, appgraph.TransactionTimeout(getenv))
	semanticEntityWriter, err := appgraph.SemanticEntityWriterForBackend(semanticEntityExecutor, appgraph.Neo4jBatchSize(getenv), postgres.NewGenerationFreshnessCheck(database))
	if err != nil {
		return reducer.Service{}, err
	}
	retryCfg, projectorDrainGate, handlerTimeout, handlerTimeoutOverrides, err := loadRuntimeClaimSettings(getenv, boot.graphBackend, boot.claimDomains, logger)
	if err != nil {
		return reducer.Service{}, err
	}
	workQueue, err := configureReducerQueue(database, retryCfg, boot.claimDomains, getenv, clk, instruments, logger)
	if err != nil {
		return reducer.Service{}, err
	}

	executor, err := reducer.NewDefaultRuntime(buildDefaultHandlers(defaultHandlersInput{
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
		getenv:                           getenv,
		tracer:                           tracer,
		instruments:                      instruments,
		logger:                           logger,
	}))
	if err != nil {
		return reducer.Service{}, err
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
	intentStore             *postgres.SharedIntentStore
	workQueue               postgres.ReducerQueue
	serviceExecutor         reducer.Executor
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

func buildBaseReducerService(in baseServiceInput) (reducer.Service, error) {
	winnersMaintainer, err := maintenance.SupplyChainImpactWinnersMaintainerFor(in.database, in.intentStore, in.getenv, in.tracer, in.instruments, in.logger)
	if err != nil {
		return reducer.Service{}, err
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
		return reducer.Service{}, fmt.Errorf("configure reducer work wake: %w", err)
	}
	var workWake reducer.WorkWakeSource
	if workWakeListener != nil {
		workWake = workWakeListener
	}
	return reducer.Service{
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
		QuarantineWriter:                   postgres.NewReducerInputInvalidFactStore(in.database),
		IsDeferredFailureClass:             postgres.IsNonCountingReducerRetryFailureClass,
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
