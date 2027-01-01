// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	apptelemetry "github.com/eshu-hq/eshu/go/internal/app/reducer/telemetry"
	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/reachability"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/phase/repair"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/vectors"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reachabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	// reducerClaimLeaseDuration is the lease the reducer work queue grants a claimed
	// item.
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
)

const reducerClaimLeaseDuration = handlers.ClaimLeaseDuration

// reducerHeartbeatInterval is how often the reducer service heartbeats a
// running item: half of the claim lease.
const reducerHeartbeatInterval = reducerClaimLeaseDuration / 2

// reducerWorkQueueLeaseOwner is the lease owner of the reducer work queue.
const reducerWorkQueueLeaseOwner = handlers.WorkQueueLeaseOwner

// configureReducerQueue builds the reducer work queue and applies the retry
// and claim-domain tuning loaded from the environment.
func configureReducerQueue(
	database db.ExecQueryer,
	retryCfg runtimecfg.RetryPolicyConfig,
	claimDomains []reducercontract.Domain,
	getenv func(string) string,
	clk clock.Clock,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (reducerqueue.ReducerQueue, error) {
	workQueue := reducerqueue.NewReducerQueue(database, reducerWorkQueueLeaseOwner, reducerClaimLeaseDuration)
	workQueue.Now = clk.Now
	workQueue.RetryDelay = retryCfg.RetryDelay
	workQueue.MaxAttempts = retryCfg.MaxAttempts
	workQueue.MaxRetryDelay = retryCfg.MaxRetryDelay
	workQueue.JitterFraction = retryCfg.JitterFraction
	workQueue.Instruments = instruments
	funnelEnabled, err := loadReducerBatchClaimFunnelEnabled(getenv)
	if err != nil {
		return reducerqueue.ReducerQueue{}, err
	}
	workQueue.FunnelTelemetryEnabled = funnelEnabled
	if logger != nil {
		logger.Info(
			"batch-claim funnel census configured",
			"funnel_telemetry_enabled", funnelEnabled,
		)
	}
	workQueue.Logger = logger
	workQueue.ClaimDomains = claimDomains
	return workQueue, nil
}

func configureGraphProjectionRepairQueue(
	database db.ExecQueryer,
	clk clock.Clock,
) *recovery.GraphProjectionPhaseRepairQueueStore {
	queue := recovery.NewGraphProjectionPhaseRepairQueueStore(database)
	queue.Now = clk.Now
	return queue
}

func graphProjectionPhaseRepairerFor(
	queue readiness.PhaseRepairQueue,
	database db.ExecQueryer,
	stateStore *phase.GraphProjectionPhaseStateStore,
	config repair.Config,
	clk clock.Clock,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *repair.Repairer {
	return &repair.Repairer{
		Queue:       queue,
		AcceptedGen: liveness.NewAcceptedGenerationLookup(database),
		StateLookup: stateStore,
		Publisher:   stateStore,
		Config:      config,
		Now:         clk.Now,
		Instruments: instruments,
		Logger:      logger,
	}
}

func reducerGraphDrainFor(enabled bool, queryer db.Queryer) projection.ReducerGraphDrain {
	if !enabled {
		return nil
	}
	return observer.NewReducerGraphDrain(queryer)
}

// registerReducerObservableGauges wires the reducer's OpenTelemetry observable
// gauges and returns the background refreshers that feed them, graph first
// then Postgres.
func registerReducerObservableGauges(
	ctx context.Context,
	instruments *telemetry.Instruments,
	meter metric.Meter,
	database *sql.DB,
	activeWorkers *atomic.Int64,
	graphOrphanObserver telemetry.GraphOrphanObserver,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	logger *slog.Logger,
) (graphRefresher *snapshot.Refresher, postgresRefresher *snapshot.Refresher, err error) {
	queueObserver, _, closeQueueObserver, err := apptelemetry.OpenReducerQueueObserver(ctx, getenv, database, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("open reducer queue gauge observer: %w", err)
	}
	defer func() {
		if err != nil {
			_ = closeQueueObserver()
		}
	}()
	workerObserver := apptelemetry.ReducerWorkerObserver{Active: activeWorkers}
	if err := telemetry.RegisterObservableGauges(instruments, meter, nil, workerObserver); err != nil {
		return nil, nil, fmt.Errorf("register worker observable gauge: %w", err)
	}

	acceptanceObserver := intentsstore.NewSharedProjectionAcceptanceStore(postgres.SQLDB{DB: database})
	workflowFamilyQueueObserver := workflowcontrol.NewWorkflowControlStore(postgres.SQLDB{DB: database})
	activeGenerationObserver := maintenance.ActiveGenerationAgeObserverFor(postgres.SQLDB{DB: database}, maintenance.LoadGenerationLivenessConfig(getenv))
	poisonObserver := maintenance.PoisonLivenessObserverFor(postgres.SQLDB{DB: database})
	postgresRefresher, err = apptelemetry.RegisterPostgresBackedGauges(
		instruments, meter, queueObserver, acceptanceObserver,
		workflowFamilyQueueObserver, workflowFamilyQueueObserver, activeGenerationObserver, poisonObserver,
		getenv, logger,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := apptelemetry.RegisterContentPolicyRawRowsGauge(postgresRefresher, instruments, meter, apptelemetry.ContentPolicyRawRowsObserverFor(database)); err != nil {
		return nil, nil, err
	}

	graphRefresher, err = apptelemetry.RegisterGraphBackedGauges(instruments, meter, graphReader, graphOrphanObserver, getenv, logger)
	if err != nil {
		return nil, nil, err
	}
	apptelemetry.AttachPostgresGaugeCloser(postgresRefresher, closeQueueObserver)
	return graphRefresher, postgresRefresher, nil
}

func graphOrphanObserver(service engine.Service) telemetry.GraphOrphanObserver {
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Sweeper == nil {
		return nil
	}
	observer, _ := service.GraphOrphanSweepRunner.Sweeper.(telemetry.GraphOrphanObserver)
	return observer
}

func newCrossScopeCompletionStore(database db.ExecQueryer, logger *slog.Logger) *completionstore.CrossScopeCompletionStore {
	store := completionstore.NewCrossScopeCompletionStore(database)
	store.Logger = logger
	return store
}

func reducerDomainStrings(domains []reducercontract.Domain) []string {
	values := make([]string, 0, len(domains))
	for _, domain := range domains {
		values = append(values, string(domain))
	}
	return values
}

func codeReachabilityProjectionRunnerFor(
	database db.ExecQueryer,
	sharedCfg worker.RunnerConfig,
	concurrency int,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *reachability.CodeReachabilityProjectionRunner {
	store := reachabilitystore.NewCodeReachabilityStore(database)
	store.Logger = logger
	store.DeltaLoadObserver = instruments.RecordCodeReachabilityDeltaLoad
	maxPollInterval, auditInterval, idleProbeDisabled := loadCodeReachabilityProjectionIdleTuning(getenv)
	return &reachability.CodeReachabilityProjectionRunner{
		InputLoader: store,
		RowWriter:   store,
		Config: reachability.CodeReachabilityProjectionRunnerConfig{
			PollInterval:     sharedCfg.PollInterval,
			BatchLimit:       sharedCfg.BatchLimit,
			Concurrency:      concurrency,
			MaxPollInterval:  maxPollInterval,
			AuditInterval:    auditInterval,
			DisableIdleProbe: idleProbeDisabled,
		},
		Instruments: instruments,
		Logger:      logger,
	}
}

const searchVectorSeedTimeout = 5 * time.Minute

func seedSearchVectorScopeState(
	seedCtx context.Context,
	runner *vectors.SearchVectorBuildRunner,
	database db.ExecQueryer,
	logger *slog.Logger,
) error {
	if runner == nil {
		return nil
	}
	identity := search.EshuSearchVectorIdentity{
		ProviderProfileID:  runner.Config.ProviderProfileID,
		SourceClass:        runner.Config.SourceClass,
		EmbeddingModelID:   runner.Config.EmbeddingModelID,
		VectorIndexVersion: runner.Config.VectorIndexVersion,
	}
	if logger != nil {
		logger.Info(
			"seeding search vector scope state",
			"provider_profile_id", identity.ProviderProfileID,
			"embedding_model_id", identity.EmbeddingModelID,
		)
	}
	seedStart := time.Now()
	seedCtx, seedCancel := context.WithTimeout(seedCtx, searchVectorSeedTimeout)
	defer seedCancel()
	result, err := search.SeedSearchVectorScopeState(seedCtx, database, identity)
	if err != nil {
		return fmt.Errorf("seed search vector scope state: %w", err)
	}
	if logger != nil {
		logger.Info(
			"search vector scope state seeded",
			"duration", time.Since(seedStart).String(),
			"projection_rows_seeded", result.ProjectionRowsSeeded,
			"failed_generation_scopes_skipped", result.FailedScopesSkipped,
		)
	}
	return nil
}

func newRepoDependencyProjectionRunner(
	intentStore *intentsstore.SharedIntentStore,
	database db.ExecQueryer,
	edgeWriter *edgewriter.EdgeWriter,
	workQueue reducerqueue.ReducerQueue,
	relationshipGenerationActive accepted.RelationshipGenerationActiveLookup,
	acceptedGenerationPrefetch model.AcceptedGenerationPrefetch,
	workloadReadinessPrefetch readiness.ReadinessPrefetch,
	repoDependencyCfg dependency.RepoDependencyProjectionRunnerConfig,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *dependency.RepoDependencyProjectionRunner {
	gatedPrefetch := accepted.GatePrefetchOnActive(
		func(ctx context.Context, intents []model.Row) (accepted.Lookup, error) {
			return acceptedGenerationPrefetch(ctx, intents)
		},
		relationshipGenerationActive,
		instruments,
	)
	return &dependency.RepoDependencyProjectionRunner{
		IntentReader:                    intentStore,
		LeaseManager:                    intentStore,
		AcceptanceUnitGate:              freshness.NewRepoDependencyAcceptanceUnitGate(handlers.ReducerBeginner(database)),
		EdgeWriter:                      edgeWriter,
		WorkloadMaterializationReplayer: workQueue,
		WorkloadReadinessPrefetch:       workloadReadinessPrefetch,
		GenerationFreshness:             pgingestion.NewGenerationFreshnessCheck(database),
		AcceptedGen: accepted.GateOnActive(
			liveness.NewAcceptedGenerationLookup(database),
			relationshipGenerationActive,
			instruments,
		),
		AcceptedGenPrefetch: func(ctx context.Context, intents []model.Row) (model.AcceptedGenerationLookup, error) {
			return gatedPrefetch(ctx, intents)
		},
		CanonicalQuiescence: observer.NewReducerGraphDrain(database),
		ProjectionEpoch:     dependency.RepoDependencyProjectionEpoch,
		StaleEpochReopener:  intentStore,
		Config:              repoDependencyCfg,
		Tracer:              tracer,
		Instruments:         instruments,
		Logger:              logger,
	}
}

func newReducerFactStore(
	database db.ExecQueryer,
	identityCache *liveness.IdentityEpochCache,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *factstore.FactStore {
	store := factstore.NewFactStore(database)
	if identityCache != nil {
		store = factstore.NewFactStoreWithIdentityCache(database, identityCache)
	}
	return store.WithInstruments(instruments).WithLogger(logger)
}

// newCanonicalLogger builds the canonical JSON logger and binds it as
// slog.Default, so package-level slog calls and helpers that fall back
// to slog.Default emit canonical records instead of Go's plain-text
// handler output (#13579). A nil writer uses the canonical destination;
// tests pass a capture buffer.
func newCanonicalLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	logger := telemetry.NewLoggerWithWriter(bootstrap, "reducer", "reducer", writer)
	slog.SetDefault(logger)
	return logger
}
